package tui

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/name"
	"github.com/babarot/tfx/internal/policy"
)

// The file operations, as the screen starts and follows them: each runs as
// a job in the engine, and the screen shows its progress on the status
// line, asks the user when a file is in the way, and says how it ended.
//
// An operation acts on the marked files, or on the file under the cursor
// when none is marked: never on the cursor while files are marked. The
// marks are cleared once the operation is started, or confirmed when it
// asks, however it ends; retry does again what failed.

// targets are the paths and shown names an operation in p acts on: the
// marked files, or the one under the cursor, in whatever directory of the
// tree they are.
func (m *Model) targets(p *tab) (paths, shown []string) {
	if !p.loaded || p.err != nil || m.stillReading(p) {
		return nil, nil
	}
	rows := p.marked()
	if len(rows) == 0 {
		r, ok := p.current()
		if !ok {
			return nil, nil
		}
		if r.gone {
			m.line.Refuse(m.now(), r.disp+" is gone")
			return nil, nil
		}
		rows = []row{r}
	}
	for _, r := range rows {
		paths = append(paths, r.path())
		shown = append(shown, r.disp)
	}
	return paths, shown
}

// items says how many files a list of shown names is, in a few words.
func items(shown []string) string {
	if len(shown) == 1 {
		return shown[0]
	}
	return fmt.Sprintf("%d items", len(shown))
}

// transfer copies or moves the targets of p to the other pane's directory:
// the directory of its tab, even where it shows a tree, so that where the
// files go does not hang on where its cursor is.
func (m *Model) transfer(p *tab, kind engine.JobKind) {
	other := m.panes[1-m.active].tab()
	if !other.loaded || other.err != nil {
		m.line.Refuse(m.now(), kind.String()+": the other pane shows no directory")
		return
	}
	if other.reshown {
		m.line.Refuse(m.now(), kind.String()+": still reading "+m.shownPath(other.path))
		return
	}
	if inArchive(other.path) {
		m.line.Refuse(m.now(), kind.String()+": "+readOnly)
		return
	}
	paths, shown := m.targets(p)
	if len(paths) == 0 {
		return
	}
	if err := policy.Sources(paths); err != nil {
		m.line.Refuse(m.now(), kind.String()+": "+err.Error())
		return
	}
	m.start(p, engine.JobSpec{Kind: kind, Sources: paths, Dest: other.path})
	verb := map[engine.JobKind]string{engine.JobCopy: "copying", engine.JobMove: "moving"}[kind]
	m.line.Say(m.now(), verb+" "+items(shown)+" to "+m.shownPath(other.path))
}

// trash sends the targets of p to the trash, by the command of the config
// file. With none set, it says so and names the key that deletes for
// good: it does not delete instead, which could not be undone.
func (m *Model) trash(p *tab) {
	if len(m.set.Trash) == 0 {
		why := "trash: no [trash] command is set"
		if keys := m.km.Keys("delete"); len(keys) > 0 {
			why += "; " + keys[0] + " deletes for good"
		}
		m.line.Refuse(m.now(), why)
		return
	}
	paths, shown := m.targets(p)
	if len(paths) == 0 {
		return
	}
	m.start(p, engine.JobSpec{Kind: engine.JobTrash, Sources: paths, Dest: p.path})
	m.line.Say(m.now(), "sending "+items(shown)+" to the trash")
}

// delete deletes the targets of p for good, once the user says yes.
func (m *Model) delete(p *tab) {
	paths, shown := m.targets(p)
	if len(paths) == 0 {
		return
	}
	body := []string{fmt.Sprintf("%s will be deleted for good.", items(shown)), "This cannot be undone.", ""}
	for _, s := range shown {
		body = append(body, "  "+s)
	}
	m.openPopup(&confirmPopup{title: "delete " + items(shown), body: body, yes: "delete", hold: holdDirs(p, paths), run: func() tea.Cmd {
		m.start(p, engine.JobSpec{Kind: engine.JobDelete, Sources: paths, Dest: p.path})
		m.line.Say(m.now(), "deleting "+items(shown))
		return nil
	}})
}

// start starts spec and clears p's marks: they were what it acts on.
func (m *Model) start(p *tab, spec engine.JobSpec) {
	id := m.eng.Start(spec)
	m.jobs[id] = engine.Job{ID: id, Spec: spec, State: engine.JobWaiting}
	m.jobOrder = append(m.jobOrder, id)
	clear(p.marks)
}

// retry does again what the last job with failures failed at, deciding
// every step anew; with none, it reads the active pane again.
func (m *Model) retry(p *tab) {
	for _, id := range slices.Backward(m.jobOrder) {
		j := m.jobs[id]
		if j.State != engine.JobDone || len(j.Failed) == 0 || m.retried[id] {
			continue
		}
		m.retried[id] = true
		if nid := m.eng.Retry(id); nid != 0 {
			spec := j.Spec
			spec.Sources = nil
			for _, f := range j.Failed {
				spec.Sources = append(spec.Sources, f.Source)
			}
			m.jobs[nid] = engine.Job{ID: nid, Spec: spec, State: engine.JobWaiting}
			m.jobOrder = append(m.jobOrder, nid)
			m.line.Say(m.now(), fmt.Sprintf("trying the %s of %d again", j.Spec.Kind, len(j.Failed)))
		}
		return
	}
	for _, d := range p.listings() {
		m.eng.Reload(d.view)
	}
}

// running is how many jobs have not ended.
func (m *Model) running() int {
	n := 0
	for _, j := range m.jobs {
		if !j.Ended() {
			n++
		}
	}
	return n
}

// quit quits, once the user says yes when jobs are running: they are
// stopped, and what they were writing removed.
func (m *Model) quit() tea.Cmd {
	n := m.running()
	if n+m.commands == 0 {
		return m.bye()
	}
	if c, ok := m.pop.(*confirmPopup); ok && c.quit {
		// Asked to quit again while asked: quit.
		return c.run()
	}
	var what string
	switch {
	case n == 1:
		what = "a job"
	case n > 1:
		what = fmt.Sprintf("%d jobs", n)
	}
	switch {
	case m.commands > 0 && what != "":
		what += " and " + plural(m.commands, "command")
	case m.commands > 0:
		what = plural(m.commands, "command")
	}
	what += map[bool]string{true: " is", false: " are"}[n+m.commands == 1]
	m.openPopup(&confirmPopup{
		title: "quit", quit: true, yes: "quit",
		body: []string{what + " running.", "Quit, and stop them?" + map[bool]string{true: " What the jobs were writing is removed.", false: ""}[n > 0]},
		run: func() tea.Cmd {
			for id, j := range m.jobs {
				if !j.Ended() {
					m.eng.Stop(id)
				}
			}
			return m.bye()
		},
	})
	return nil
}

// jobEvent takes a job's state: it is kept for the status line and the
// list of jobs, and its end is told.
func (m *Model) jobEvent(j engine.Job) {
	prev, known := m.jobs[j.ID]
	m.jobs[j.ID] = j
	m.measure(j)
	if j.Ended() {
		delete(m.stopping, j.ID)
	}
	if !known {
		m.jobOrder = append(m.jobOrder, j.ID)
	}
	if c, ok := m.pop.(*conflictPopup); ok && c.job == j.ID && (j.Question == nil || j.Question.Dst != c.q.Dst) {
		m.closePopup()
	}
	if j.Ended() && !prev.Ended() {
		m.ended(j)
	}
}

// ended says how a job ended.
func (m *Model) ended(j engine.Job) {
	what := j.Spec.Kind.String()
	notes := ""
	if len(j.Notes) > 0 {
		notes = fmt.Sprintf(" · %d notes in the log", len(j.Notes))
	}
	switch j.State {
	case engine.JobStopped:
		// How far it went: what it did before is not undone. It is said
		// as items done, not as items copied or moved, since a move that
		// stops may have copied an item it has not yet taken away.
		far := ""
		if j.ItemsTotal > 1 {
			far = fmt.Sprintf(" after %d of %d items", j.Items, j.ItemsTotal)
		}
		m.line.Say(m.now(), what+" stopped"+far+notes)
	case engine.JobUnsure:
		m.fail(what + ": not known whether a step took effect; nothing was cleaned up, see the log")
	default:
		if len(j.Failed) > 0 {
			why := fmt.Sprintf("%s: %d failed: %s", what, len(j.Failed), jobError(j.Failed[0]))
			if keys := m.km.Keys("retry"); len(keys) > 0 {
				why += " · " + keys[0] + " tries again"
			}
			m.fail(why)
			return
		}
		done := map[engine.JobKind]string{
			engine.JobCopy: "copied %s", engine.JobMove: "moved %s", engine.JobDelete: "deleted %s",
			engine.JobMkdir: "made %s", engine.JobTrash: "sent %s to the trash", engine.JobExtract: "extracted %s",
		}[j.Spec.Kind]
		m.line.Say(m.now(), fmt.Sprintf(done, jobItems(j))+notes)
	}
}

// jobItems says what a job acts on, in a few words.
func jobItems(j engine.Job) string {
	paths := j.Spec.Sources
	if j.Spec.Kind == engine.JobMkdir {
		paths = []string{j.Spec.Dest}
	}
	if len(paths) == 1 {
		return name.Display(strings.TrimSuffix(filepath.Base(paths[0]), model.ArchiveMark))
	}
	return fmt.Sprintf("%d items", len(paths))
}

// jobError is why a source failed, in a few words: the system's reason
// without the paths, which the log has.
func jobError(f engine.Failure) string {
	err := f.Err
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		err = pe.Err
	} else if le, ok := errors.AsType[*os.LinkError](err); ok {
		err = le.Err
	}
	why := err.Error()
	if errors.Is(err, errors.ErrUnsupported) {
		why = "this volume cannot do it without the risk of replacing a file"
	}
	return name.Display(filepath.Base(f.Source)) + ": " + why
}

// askNext opens the question of the first job that asks, when no popup is
// open: a question waits while the user is in another popup, so that a
// key meant for it does not answer the question.
func (m *Model) askNext() {
	// A question waits for what is being typed, a popup's or a search's,
	// and for the log being read: a key meant for it would answer the
	// question.
	if m.pop != nil || m.search != nil || m.logOpen {
		return
	}
	for _, id := range m.jobOrder {
		j := m.jobs[id]
		if j.State == engine.JobAsking && j.Question != nil && m.hidden[id] != j.Question.Dst {
			m.openPopup(&conflictPopup{job: id, kind: j.Spec.Kind, q: *j.Question})
			return
		}
	}
}

// jobActivities are the jobs not ended, as the status line shows them.
func (m *Model) jobActivities() []string {
	var as []string
	for _, id := range m.jobOrder {
		j := m.jobs[id]
		if j.Ended() {
			continue
		}
		if m.stopping[j.ID] {
			as = append(as, j.Spec.Kind.String()+" "+jobItems(j)+": stopping…")
			continue
		}
		as = append(as, jobState(j, m.km.Keys("jobs")))
	}
	return as
}

// jobState is a job not ended, in a few words.
func jobState(j engine.Job, jobsKeys []string) string {
	what := j.Spec.Kind.String() + " " + jobItems(j)
	switch j.State {
	case engine.JobWaiting:
		return what + ": waiting for another job"
	case engine.JobAsking:
		if len(jobsKeys) > 0 {
			return what + ": asks, " + jobsKeys[0]
		}
		return what + ": asks"
	}
	switch {
	case j.Total > 0:
		return fmt.Sprintf("%s %d%%", what, min(j.Bytes*100/j.Total, 100))
	case j.ItemsTotal > 0:
		return fmt.Sprintf("%s %d/%d", what, j.Items, j.ItemsTotal)
	}
	return what + "…"
}

// confirmPopup asks yes or no before what cannot be undone. Only the key
// says yes: no click does, and enter does not either, so that a key
// pressed out of habit does not delete.
type confirmPopup struct {
	title string
	body  []string
	top   int
	// yes is the words of the yes key; run is what it does.
	yes string
	run func() tea.Cmd
	// quit marks the question asked before quitting.
	quit bool
	// hold holds the directories of the files it acts on; none for a
	// question about no file.
	hold dirHold
}

func (c *confirmPopup) spec(m *Model) popupSpec {
	return popupSpec{title: c.title, body: c.body, bodyTop: &c.top, keys: []popupKey{{
		action: "confirm", words: c.yes,
		run: func() tea.Cmd { m.closePopup(); return c.run() },
	}}}
}

func (c *confirmPopup) held() dirHold { return c.hold }

// conflictPopup asks what to do with a file in the way of a job. esc puts
// the question aside; the list of jobs opens it again.
type conflictPopup struct {
	job  uint64
	kind engine.JobKind
	q    engine.Question
	top  int
}

func (c *conflictPopup) spec(m *Model) popupSpec {
	when := func(t time.Time) string { return t.In(m.loc).Format("2006-01-02 15:04:05") }
	src, dst := c.q.SrcWas, c.q.DstWas
	// Compared as shown, to the second: a difference not shown is not
	// told.
	newer := ""
	switch st, dt := src.ModTime.Truncate(time.Second), dst.ModTime.Truncate(time.Second); {
	case st.After(dt):
		newer = " (newer)"
	case dt.After(st):
		newer = " (older)"
	}
	// Paths are cut at their start: their end says where.
	room := popupWide - 12
	body := []string{
		name.Display(filepath.Base(c.q.Dst)) + " is already there.",
		"",
		fmt.Sprintf("  this   %8s  %s%s", human(src.Size), when(src.ModTime), newer),
		fmt.Sprintf("  there  %8s  %s", human(dst.Size), when(dst.ModTime)),
		"",
		"  from   " + fitLeft(m.shownPath(filepath.Dir(c.q.Src)), room),
		"  to     " + fitLeft(m.shownPath(filepath.Dir(c.q.Dst)), room),
	}
	answer := func(a engine.Answer) func() tea.Cmd {
		return func() tea.Cmd {
			m.eng.Answer(c.job, a)
			if a == engine.StopJob {
				m.stopping[c.job] = true
			}
			m.closePopup()
			delete(m.hidden, c.job)
			// Answered: not asked again until the job asks anew.
			if j, ok := m.jobs[c.job]; ok && j.State == engine.JobAsking {
				j.State, j.Question = engine.JobRunning, nil
				m.jobs[c.job] = j
			}
			return nil
		}
	}
	return popupSpec{
		title: c.kind.String() + ": a file is in the way", wide: true, body: body, bodyTop: &c.top,
		keys: []popupKey{
			{"overwrite", "overwrite", answer(engine.Overwrite)},
			{"skip", "skip", answer(engine.Skip)},
			{"keep_both", "keep both", answer(engine.KeepBoth)},
			{"stop_job", "stop", answer(engine.StopJob)},
		},
	}
}

// hide puts the question aside, when the popup closes unanswered.
func (c *conflictPopup) hide(m *Model) { m.hidden[c.job] = c.q.Dst }

// jobsPopup lists the jobs, the latest first: choose opens the question
// of one that asks, and stop stops one, pressed twice. Its foot shows
// only the keys that do something to the job chosen.
type jobsPopup struct {
	sel, top int
	// armed is the job the stop key was pressed on once, until armedUntil:
	// pressed again by then, it stops the job.
	armed      uint64
	armedUntil time.Time
}

// stopAgainWithin is how soon the stop key is to be pressed again to stop
// a job: a single press, as a key hit by mistake, stops nothing.
const stopAgainWithin = 3 * time.Second

// shownJobs are the jobs the list shows, the latest first: the latest
// maxJobsShown, and every job not ended, however old, so that it can be
// stopped or answered there.
func (m *Model) shownJobs() []engine.Job {
	var js []engine.Job
	for _, id := range slices.Backward(m.jobOrder) {
		if j := m.jobs[id]; len(js) < maxJobsShown || !j.Ended() {
			js = append(js, j)
		}
	}
	return js
}

// maxJobsShown is how many jobs the list shows besides those not ended.
const maxJobsShown = 100

func (p *jobsPopup) spec(m *Model) popupSpec {
	js := m.shownJobs()
	var list []listItem
	for _, j := range js {
		text := j.Spec.Kind.String() + " " + jobItems(j)
		switch j.Spec.Kind {
		case engine.JobCopy, engine.JobMove:
			text += " to " + m.shownPath(j.Spec.Dest)
		case engine.JobExtract:
			text += " to " + m.shownPath(filepath.Join(j.Spec.Dest, j.Spec.As))
		}
		note := jobNote(j)
		if m.stopping[j.ID] {
			note = "stopping…"
		}
		list = append(list, listItem{text: text, note: note, draw: m.jobItem(j)})
	}
	if len(list) == 0 {
		return popupSpec{title: "jobs", body: []string{"No job yet."}, bodyTop: &p.top}
	}
	p.sel = max(0, min(p.sel, len(list)-1))
	chosen := func() (engine.Job, bool) {
		if p.sel < len(js) {
			return js[p.sel], true
		}
		return engine.Job{}, false
	}
	sp := popupSpec{title: "jobs", wide: true, list: &popupList{items: list, sel: &p.sel, top: &p.top, height: 2}}
	j, ok := chosen()
	if !ok {
		return sp
	}
	if j.State == engine.JobAsking {
		sp.accept = func() tea.Cmd {
			delete(m.hidden, j.ID)
			m.closePopup()
			m.askNext()
			return nil
		}
		sp.acceptWords = "answer"
	}
	if !j.Ended() && !m.stopping[j.ID] {
		armed := p.armed == j.ID && m.now().Before(p.armedUntil)
		words := "stop"
		if armed {
			words = "again to stop"
		}
		sp.keys = []popupKey{{"stop_job", words, func() tea.Cmd {
			if armed {
				p.armed = 0
				m.stopJob(j.ID)
				return nil
			}
			p.armed, p.armedUntil = j.ID, m.now().Add(stopAgainWithin)
			return nil
		}}}
	}
	return sp
}

// jobItem draws a job in the list of jobs, in two rows as the job list
// does, with where it writes and, once ended, its state on the first row.
func (m *Model) jobItem(j engine.Job) func(w int, sel bool) []line {
	return func(w int, sel bool) []line {
		on := func(st lipgloss.Style) lipgloss.Style { return st }
		if sel {
			bg := m.st.popSel.GetBackground()
			on = func(st lipgloss.Style) lipgloss.Style { return st.Background(bg) }
		}
		look := jobLook{on: on}
		if keys := m.km.Keys("choose"); len(keys) > 0 {
			look.answer = keys[0]
		}
		switch j.Spec.Kind {
		case engine.JobCopy, engine.JobMove:
			look.dest = m.shownPath(j.Spec.Dest)
		case engine.JobExtract:
			look.dest = m.shownPath(filepath.Join(j.Spec.Dest, j.Spec.As))
		}
		if j.Ended() {
			look.note = jobNote(j)
		}
		var rows []line
		for _, l := range m.jobLines(j, w-2, look) {
			var r line
			r.add(on(m.st.pop), " ")
			r.addLine(l)
			r.add(on(m.st.pop), " ")
			rows = append(rows, r)
		}
		return rows
	}
}

// armedDue is when the stop key pressed once in the list of jobs stops
// waiting for the second press, or zero.
func (m *Model) armedDue(now time.Time) time.Time {
	if p, ok := m.pop.(*jobsPopup); ok && p.armed != 0 && now.Before(p.armedUntil) {
		return p.armedUntil
	}
	return time.Time{}
}

// stopJob asks the engine to stop job id, and marks it as asked until it
// ends: the engine tells only its end, which can take a while.
func (m *Model) stopJob(id uint64) {
	m.eng.Stop(id)
	m.stopping[id] = true
}

// jobNote is a job's state at the right of the list.
func jobNote(j engine.Job) string {
	switch j.State {
	case engine.JobWaiting:
		return "waiting"
	case engine.JobAsking:
		return "asks"
	case engine.JobStopped:
		return "stopped"
	case engine.JobUnsure:
		return "not known"
	case engine.JobDone:
		if len(j.Failed) > 0 {
			return fmt.Sprintf("%d failed", len(j.Failed))
		}
		return "done"
	}
	if j.Total > 0 {
		return fmt.Sprintf("%d%%", min(j.Bytes*100/j.Total, 100))
	}
	return "running"
}

// mkdirPopup makes a directory in dir: that of the row under its pane's
// cursor.
type mkdirPopup struct {
	pane   *tab
	dir    string
	hold   dirHold
	text   *input
	note   string
	failed bool
}

func (k *mkdirPopup) held() dirHold { return k.hold }

func (k *mkdirPopup) spec(m *Model) popupSpec {
	return popupSpec{
		title: "make a directory in " + m.shownPath(k.dir), wide: true, text: k.text,
		note: k.note, failed: k.failed,
		accept: func() tea.Cmd {
			n := k.text.String()
			if err := policy.CheckName(n); err != nil {
				k.note, k.failed = err.Error(), true
				return nil
			}
			m.closePopup()
			id := m.eng.Start(engine.JobSpec{Kind: engine.JobMkdir, Dest: filepath.Join(k.dir, n)})
			m.jobs[id] = engine.Job{ID: id, Spec: engine.JobSpec{Kind: engine.JobMkdir, Dest: filepath.Join(k.dir, n)}}
			m.jobOrder = append(m.jobOrder, id)
			return nil
		},
		acceptWords: "make",
	}
}

func (m *Model) mkdir(p *tab) {
	if !p.loaded || p.err != nil {
		return
	}
	// In the directory of the row under the cursor; on the parent row,
	// or a loading row, in the tab's.
	dir := p.path
	if r, ok := p.current(); ok {
		dir = r.dir
	}
	m.openPopup(&mkdirPopup{pane: p, dir: dir, hold: holdDirs(p, nil, dir), text: newInput("")})
}

// leftByBB reports whether n is a name tfx gives a file it writes for a
// moment, or one it replaces: a pane showing one marks it as left behind,
// since the files this run is writing are not shown.
func leftByBB(n string) bool {
	return strings.HasPrefix(n, engine.TempPrefix) || strings.HasPrefix(n, engine.OldPrefix)
}

// sayLeft tells, once for each directory, of the files a tfx left in d:
// the user decides whether to delete them. On a volume where a name is
// taken with an empty file before it is given, an empty file or directory
// under a real name may be left too.
func (m *Model) sayLeft(d *listing) {
	if m.leftSaid[d.path] || !slices.ContainsFunc(d.list, func(r row) bool { return r.left }) {
		return
	}
	m.leftSaid[d.path] = true
	m.line.Say(m.now(), "files left by a stopped tfx are marked: delete them if not needed (on some volumes it may also leave an empty file or directory under a real name)")
}

// The width of the job list: a share of the screen, kept between a least
// and a most. It follows the screen alone, so that it does not change while
// the list is shown, as jobs come and go; a name wider than it is cut.
const (
	jobListMinWidth = 44
	jobListMaxWidth = 72
	jobListShare    = 45 // percent of the screen
)

// jobListWidth is the width of the job list on this screen.
func (m *Model) jobListWidth() int {
	return min(max(m.width*jobListShare/100, jobListMinWidth), jobListMaxWidth)
}

// jobKindWidth is the width the kind of a job is padded to, so that the
// names start in one column: that of the longest kind, extract.
const jobKindWidth = len("extract")

// jobListFits says the job list is drawn: no viewer covers the panes, and
// they have room for it, with a job at least.
func (m *Model) jobListFits() bool {
	return m.view == nil && m.width >= jobListMinWidth+4 && m.bodyHeight() >= 6
}

// drawJobList is the list of the jobs running, floating at the bottom
// right of the panes: it takes no key, so its frame is not in the accent
// color; a click opens the list of jobs on the job clicked. None is drawn
// when no job runs. Each job takes two lines: its kind and what it acts
// on, then its progress. It keeps in jobRows the job of each of its rows.
func (m *Model) drawJobList() []string {
	if !m.jobListFits() {
		return nil
	}
	width := m.jobListWidth()
	inner := width - 4
	key := ""
	if keys := m.km.Keys("jobs"); len(keys) > 0 {
		key = keys[0]
	}
	var jobs [][]line
	var ids []uint64
	for _, id := range m.jobOrder {
		if j := m.jobs[id]; !j.Ended() {
			jobs = append(jobs, m.jobLines(j, inner, jobLook{answer: key}))
			ids = append(ids, id)
		}
	}
	if len(jobs) == 0 {
		return nil
	}
	// It leaves a line above it and one below, inside the body; when the
	// jobs do not fit, the last line says how many more there are.
	room := m.bodyHeight() - 4
	var rows []line
	m.jobRows = []uint64{0} // the top of the frame
	n := len(jobs)
	if n*2 > room {
		n = (room - 1) / 2
	}
	for i, j := range jobs[:n] {
		rows = append(rows, j...)
		m.jobRows = append(m.jobRows, ids[i], ids[i])
	}
	if n < len(jobs) {
		more := fmt.Sprintf("and %d more", len(jobs)-n)
		if key != "" {
			more += ", " + key
		}
		var l line
		l.add(m.st.dim, more)
		rows = append(rows, l)
		m.jobRows = append(m.jobRows, 0)
	}
	var out []string
	var top line
	top.add(m.st.border, "╭ ")
	top.add(m.st.pathOff, "jobs")
	top.add(m.st.border, " "+strings.Repeat("─", inner-4)+"╮")
	out = append(out, top.fill(m.st.base, width))
	for _, r := range rows {
		var l line
		l.add(m.st.border, "│ ")
		l.addLine(line{s: r.fill(m.st.base, inner), w: inner})
		l.add(m.st.border, " │")
		out = append(out, l.fill(m.st.base, width))
	}
	// The bottom of the frame says the key that opens the list of jobs,
	// where they are stopped and answered: this list takes no key.
	var bottom line
	words := " stop · answer "
	if key == "" || ansi.StringWidth(key+words)+4 > width {
		bottom.add(m.st.border, "╰"+strings.Repeat("─", width-2)+"╯")
	} else {
		bottom.add(m.st.border, "╰"+strings.Repeat("─", width-3-ansi.StringWidth(" "+key+words)))
		bottom.add(m.st.jobStat, " "+key)
		bottom.add(m.st.label, words)
		bottom.add(m.st.border, "─╯")
	}
	m.jobRows = append(m.jobRows, 0)
	return append(out, bottom.fill(m.st.base, width))
}

// jobListClick opens the list of jobs on the job at row y of the job list,
// or on the latest job when y is on its frame.
func (m *Model) jobListClick(y int) {
	p := &jobsPopup{}
	if y >= 0 && y < len(m.jobRows) && m.jobRows[y] != 0 {
		for i, j := range m.shownJobs() {
			if j.ID == m.jobRows[y] {
				p.sel = i
			}
		}
	}
	m.openPopup(p)
}

// jobLook is how jobLines draws a job: on gives a style the background of
// the row; answer is the key that answers a job that asks; dest and note,
// in the list of jobs, are where the job writes and its state, on the
// first line.
type jobLook struct {
	on         func(lipgloss.Style) lipgloss.Style
	answer     string
	dest, note string
}

// jobLines are the two lines of a job, inner cells wide: its kind and what
// it acts on, then a bar, how far it is, its speed and the time it has
// left, or why it does not go on, or how it ended.
func (m *Model) jobLines(j engine.Job, inner int, look jobLook) []line {
	on := look.on
	if on == nil {
		on = func(st lipgloss.Style) lipgloss.Style { return st }
	}
	done2 := func(a, b line) []line {
		return []line{{s: a.fill(on(m.st.base), inner), w: inner}, {s: b.fill(on(m.st.base), inner), w: inner}}
	}
	var first line
	first.add(on(m.st.label), fmt.Sprintf("%-*s ", jobKindWidth, j.Spec.Kind.String()))
	room := inner - first.w
	if look.note != "" {
		room -= ansi.StringWidth(look.note) + 1
	}
	n, one := jobName(j)
	need := ansi.StringWidth(n)
	if one {
		need += 2
	}
	// The name comes first; where the job writes takes what is left, cut
	// at its start, and is left out when too little is.
	nameW, dest := min(need, room), ""
	if look.dest != "" {
		if d := " to " + look.dest; need+ansi.StringWidth(d) <= room {
			dest = d
		} else {
			nameW = min(need, max(room-ansi.StringWidth(d), room*2/3))
			if left := room - nameW - 4; left >= 8 {
				dest = " to " + fitLeft(look.dest, left)
			}
		}
	}
	if one {
		// A name is quoted, so that where it starts and ends shows, spaces
		// at its ends included; a count of items is not a name.
		head, tail, cut := cutMiddle(n, nameW-2)
		first.add(on(m.st.label), `"`)
		first.add(on(m.st.jobName), head)
		if cut {
			first.add(on(m.st.label), "…")
			first.add(on(m.st.jobName), tail)
		}
		first.add(on(m.st.label), `"`)
	} else {
		first.add(on(m.st.jobName), fit(n, nameW))
	}
	first.add(on(m.st.label), dest)
	if look.note != "" {
		first.pad(on(m.st.base), inner-ansi.StringWidth(look.note))
		st := m.st.jobStat
		if j.State == engine.JobStopped || j.State == engine.JobUnsure || len(j.Failed) > 0 {
			st = m.st.refusal
		}
		first.add(on(st), look.note)
	}

	var second line
	second.pad(on(m.st.base), jobKindWidth+1)
	rest := inner - second.w
	stopping := m.stopping[j.ID]
	if j.Ended() {
		second.add(on(m.st.dim), fit(jobOutcome(j), rest))
		return done2(first, second)
	}
	switch {
	case stopping && j.State != engine.JobRunning:
		second.add(on(m.st.refusal), fit("stopping…", rest))
		return done2(first, second)
	case j.State == engine.JobWaiting:
		second.add(on(m.st.dim), fit("waiting for another job", rest))
		return done2(first, second)
	case j.State == engine.JobAsking:
		ask := "asks: a file is in the way"
		if look.answer != "" {
			ask += ", " + look.answer
		}
		second.add(on(m.st.refusal), fit(ask, rest))
		return done2(first, second)
	}
	// Each part keeps its width while the job runs, so that the bar does
	// too: the amount is written in a width its total sets, and whether it
	// is shown depends on the widths alone.
	var done float64
	var amount string
	switch {
	case j.Total > 0:
		done = float64(j.Bytes) / float64(j.Total)
		amount = rjust(sizeText(float64(j.Bytes)), 5) + "/" + rjust(sizeText(float64(j.Total)), 5)
	case j.ItemsTotal > 0:
		done = float64(j.Items) / float64(j.ItemsTotal)
		total := fmt.Sprint(j.ItemsTotal)
		amount = rjust(fmt.Sprint(j.Items), len(total)) + "/" + total
	case stopping:
		second.add(on(m.st.refusal), fit("stopping…", rest))
		return done2(first, second)
	default:
		second.add(on(m.st.dim), "…") // not yet counted
		return done2(first, second)
	}
	done = min(done, 1)
	pct := fmt.Sprintf("%3d%%", int(done*100))
	// A job asked to stop says so in the place of its pace, in the same
	// width, until it ends: on a network volume that can take a while.
	pace, paceSt, barSt := m.paceText(j), on(m.st.jobStat), on(m.st.jobBar)
	if stopping {
		pace, paceSt, barSt = fit("stopping…", ansi.StringWidth(pace)), on(m.st.refusal), on(m.st.label)
	}
	stats := pct + " " + amount + "  "
	if rest-1-ansi.StringWidth(stats+pace) < jobBarMinWidth {
		stats = pct + "  " // the amount gives way to the bar
	}
	barW := max(rest-1-ansi.StringWidth(stats+pace), 0)
	m.addBar(&second, done, barW, barSt, on(m.st.track))
	second.add(on(m.st.base), " ")
	second.add(on(m.st.jobStat), stats)
	second.add(paceSt, pace)
	return done2(first, second)
}

// jobOutcome is how a job ended, in a few words, under its name in the
// list of jobs.
func jobOutcome(j engine.Job) string {
	switch j.State {
	case engine.JobStopped:
		if j.ItemsTotal > 1 {
			return fmt.Sprintf("stopped after %d of %d items", j.Items, j.ItemsTotal)
		}
		return "stopped"
	case engine.JobUnsure:
		return "not known whether a step took effect; see the log"
	}
	if len(j.Failed) > 0 {
		return jobError(j.Failed[0])
	}
	verb := map[engine.JobKind]string{
		engine.JobCopy: "copied", engine.JobMove: "moved", engine.JobDelete: "deleted",
		engine.JobMkdir: "made", engine.JobTrash: "sent to the trash", engine.JobExtract: "extracted",
	}[j.Spec.Kind]
	switch {
	case j.Total > 0:
		return sizeText(float64(j.Total)) + " " + verb
	case j.ItemsTotal > 1:
		return fmt.Sprintf("%d items %s", j.ItemsTotal, verb)
	}
	return verb
}

// jobBarMinWidth is the least width of a bar before the amount done is
// left out to make room for it.
const jobBarMinWidth = 6

// addBar adds a bar w cells wide, filled to done (0 to 1) in half cells,
// its filled part in st and the rest in track.
func (m *Model) addBar(l *line, done float64, w int, st, track lipgloss.Style) {
	halves := int(done*float64(w*2) + 0.5)
	full, half := halves/2, halves%2
	l.add(st, strings.Repeat("━", full))
	if half == 1 {
		l.add(st, "╸")
	}
	l.add(track, strings.Repeat("━", w-full-half))
}

// jobName is what a job acts on, as jobItems says it, and whether it is
// one name rather than a count of items.
func jobName(j engine.Job) (string, bool) {
	paths := j.Spec.Sources
	if j.Spec.Kind == engine.JobMkdir {
		paths = []string{j.Spec.Dest}
	}
	return jobItems(j), len(paths) == 1
}

// cutMiddle cuts s to w cells by putting "…" in its middle, keeping its
// extension and a few cells before it: the start and the end of a file
// name are what tell it apart. It returns what goes before and after the
// "…", and whether s was cut; when not, head is s whole.
func cutMiddle(s string, w int) (head, tail string, cut bool) {
	sw := ansi.StringWidth(s)
	if sw <= w {
		return s, "", false
	}
	if w <= 1 {
		return "", "", w == 1
	}
	ext := filepath.Ext(s)
	if len(ext) > 6 || ext == s {
		ext = ""
	}
	tailW := min(ansi.StringWidth(ext)+6, (w-1)/2)
	tail = ansi.TruncateLeft(s, sw-tailW, "")
	head = ansi.Truncate(s, w-1-ansi.StringWidth(tail), "")
	return head, tail, true
}
