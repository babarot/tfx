package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/fuzzy"
	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/migemo"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/name"
)

// The finder lists everything under the directory of the active tab, as
// the engine finds it with fd, and narrows the list as the user types:
// the paths that hold the letters typed in their order, best first (see
// internal/fuzzy), and, typed in romaji with the migemo dictionary
// loaded, those whose Japanese names read so. enter takes the tab to what
// is chosen.
//
// What fd finds comes in batches while the popup is open. Each find has a
// generation, and an event of any other is dropped: closing the popup
// stops its find, and so does opening another. Narrowing runs off the
// screen's goroutine, one at a time; each change of what is typed is a
// generation of its own, and a narrowing of an older one is dropped, so
// that a slow narrowing that ends late never moves the cursor to another
// path.

// finderPopup is the finder.
type finderPopup struct {
	// pane is the tab it was opened on, root its directory then, and gen
	// the engine's find.
	pane *tab
	root string
	gen  uint64
	text *input
	// cands are what the find sent, in the order it came. done says the
	// find ended, capped at engine.MaxFound when capped, with err when it
	// failed.
	cands  []candidate
	done   bool
	capped bool
	err    error

	// qgen is the generation of what is typed: one more at each change.
	// hits are cands narrowed by query, the first upto of them, best
	// first; with query "", the list is cands as they came. busy says a
	// narrowing runs. waiting says enter was pressed before the list was
	// narrowed by what is typed: it goes once it is, unless what is typed
	// changes or the cursor moves first.
	qgen    uint64
	query   string
	hits    []hit
	upto    int
	busy    bool
	waiting bool

	sel, top int
	// note says why what is chosen cannot be gone to.
	note string
}

// candidate is an entry the finder found: its path under the root as on
// the disk, as it is shown, and whether it is a directory.
type candidate struct {
	path, disp string
	dir        bool
}

// hit is a candidate that matches what is typed: its index, its score,
// and how many runes it has, which ranks two of a score.
type hit struct {
	i, score, n int
}

// narrowedMsg is the end of a narrowing: cands from from to upto
// narrowed by query, merged with those narrowed before.
type narrowedMsg struct {
	pop        *finderPopup
	qgen       uint64
	query      string
	from, upto int
	hits       []hit
}

// finderSpin is how often the mark that turns while fd runs moves.
const finderSpin = 100 * time.Millisecond

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// openFinder opens the finder on p's directory. Without fd it is refused;
// inside a zip the keys refuse it before. On a network volume it runs all
// the same, as the user asked for it, and says that fd walks the share.
func (m *Model) openFinder(p *tab) {
	what := m.km.Help("finder")
	switch {
	case !m.set.Finder:
		m.line.Refuse(m.now(), what+": fd is not found; install fd to find below a directory")
		return
	case p.path == "":
		return
	}
	f := &finderPopup{pane: p, root: p.path, text: newInput("")}
	f.gen = m.eng.Find(p.path, p.showHidden)
	m.openPopup(f)
	m.log.Debug("find", logging.KeyDir, p.path)
	if p.vol.Network {
		m.line.Say(m.now(), what+": fd walks the share itself, outside tfx's limits on reads; esc stops it")
	}
}

// findEvent takes what the finder found, when it is the open finder's.
func (m *Model) findEvent(fe engine.Finding) tea.Cmd {
	f, ok := m.pop.(*finderPopup)
	if !ok || f.gen != fe.Gen {
		return nil
	}
	for _, x := range fe.Found {
		f.cands = append(f.cands, candidate{path: x.Path, disp: name.Display(x.Path), dir: x.Dir})
	}
	if fe.Done {
		f.done, f.capped, f.err = true, fe.Capped, fe.Err
		if fe.Err != nil {
			m.log.Error("find failed", logging.KeyDir, f.root, logging.KeyErr, fe.Err.Error(), logging.Stderr(fe.Err))
		}
	}
	return f.kick(m)
}

// edited is what is typed changing: the cursor goes to the top, and the
// list is narrowed again.
func (f *finderPopup) edited(m *Model) tea.Cmd {
	f.qgen++
	f.sel, f.top, f.note, f.waiting = 0, 0, "", false
	return f.kick(m)
}

// kick starts narrowing the candidates not yet narrowed by what is typed,
// unless a narrowing runs: it starts the next as it ends.
func (f *finderPopup) kick(m *Model) tea.Cmd {
	if f.busy {
		return nil
	}
	q := f.text.String()
	if q == "" {
		f.query, f.hits, f.upto = "", nil, len(f.cands)
		return f.goWaiting(m)
	}
	if q == f.query && f.upto == len(f.cands) {
		return f.goWaiting(m)
	}
	base, from := f.hits, f.upto
	if q != f.query {
		base, from = nil, 0
	}
	f.busy = true
	// What is appended later is past the end of this slice: the narrowing
	// reads only what is in it, and nothing in it is written again.
	cands := slices.Clip(f.cands)
	gen, dict := f.qgen, m.dict
	return func() tea.Msg {
		return narrowedMsg{pop: f, qgen: gen, query: q, from: from, upto: len(cands), hits: narrow(cands, from, base, q, dict)}
	}
}

// narrowed takes the end of a narrowing. One of what is typed before is
// dropped. Narrowed further as more came, the cursor stays on the path it
// was on.
func (m *Model) narrowed(msg narrowedMsg) tea.Cmd {
	f := msg.pop
	f.busy = false
	if m.pop != popup(f) {
		return nil
	}
	if msg.qgen != f.qgen || (msg.query == f.query && msg.from != f.upto) {
		return f.kick(m)
	}
	keep := -1
	if msg.query == f.query && f.sel < len(f.hits) {
		keep = f.hits[f.sel].i
	}
	f.query, f.hits, f.upto = msg.query, msg.hits, msg.upto
	if keep >= 0 {
		if i := slices.IndexFunc(f.hits, func(h hit) bool { return h.i == keep }); i >= 0 {
			// The row keeps its place on the screen as rows come above it.
			f.top += i - f.sel
			f.sel = i
		}
	}
	return f.kick(m)
}

// goWaiting goes to the path chosen when enter was pressed before the
// list was narrowed by what is typed.
func (f *finderPopup) goWaiting(m *Model) tea.Cmd {
	if !f.waiting {
		return nil
	}
	f.waiting = false
	f.choose(m)
	return nil
}

// narrow narrows cands from from on by query, and merges them, best first,
// into base, which is those before narrowed by it. A path matches as
// internal/fuzzy says, or, when query is romaji and dict is loaded, by
// the Japanese words it reads as.
func narrow(cands []candidate, from int, base []hit, query string, dict *migemo.Dict) []hit {
	p := fuzzy.Compile(query)
	var mt *migemo.Matcher
	if dict != nil && isASCIIQuery(query) {
		mt = migemo.Compile(dict, query)
	}
	var found []hit
	for i := from; i < len(cands); i++ {
		if score, ok := matchCandidate(p, mt, cands[i].disp); ok {
			found = append(found, hit{i: i, score: score, n: len([]rune(cands[i].disp))})
		}
	}
	sort.Slice(found, func(a, b int) bool { return better(found[a], found[b]) })
	out := make([]hit, 0, len(base)+len(found))
	a, b := 0, 0
	for a < len(base) || b < len(found) {
		if b == len(found) || a < len(base) && !better(found[b], base[a]) {
			out = append(out, base[a])
			a++
		} else {
			out = append(out, found[b])
			b++
		}
	}
	return out
}

// better says hit a ranks before b: a higher score, then a shorter path,
// then the one found first.
func better(a, b hit) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	if a.n != b.n {
		return a.n < b.n
	}
	return a.i < b.i
}

// matchCandidate says whether disp matches, by the letters in order or by
// a reading of mt, and how well.
func matchCandidate(p fuzzy.Pattern, mt *migemo.Matcher, disp string) (int, bool) {
	if score, ok := p.Score(disp); ok {
		return score, true
	}
	if mt == nil {
		return 0, false
	}
	pos := migemoPositions(mt, disp)
	if pos == nil {
		return 0, false
	}
	return fuzzy.ScoreAt(disp, pos), true
}

// migemoPositions are the runes of disp that mt finds, nil when none.
func migemoPositions(mt *migemo.Matcher, disp string) []int {
	spans := mt.Find(disp)
	if len(spans) == 0 {
		return nil
	}
	var pos []int
	r := 0
	for b := range disp {
		for _, s := range spans {
			if b >= s[0] && b < s[1] {
				pos = append(pos, r)
				break
			}
		}
		r++
	}
	return pos
}

// matched is how many candidates the list holds.
func (f *finderPopup) matched() int {
	if f.query == "" {
		return len(f.cands)
	}
	return len(f.hits)
}

// candidateAt is the candidate of row i of the list.
func (f *finderPopup) candidateAt(i int) candidate {
	if f.query == "" {
		return f.cands[i]
	}
	return f.cands[f.hits[i].i]
}

func (f *finderPopup) spec(m *Model) popupSpec {
	n := f.matched()
	f.sel = max(0, min(f.sel, n-1))
	aside := commas(n) + "/" + commas(len(f.cands))
	if !f.done {
		aside += " " + spinner[int(m.now().UnixMilli()/finderSpin.Milliseconds())%len(spinner)]
	}
	note, failed := f.note, f.note != ""
	switch {
	case note != "":
	case f.err != nil:
		note, failed = "fd: "+f.err.Error(), true
	case f.capped:
		note = fmt.Sprintf("the first %s entries only: find in a directory further down", commas(engine.MaxFound))
	}
	empty := "(nothing matches)"
	if !f.done {
		empty = "finding…"
	}
	return popupSpec{
		title: "find in " + m.shownPath(f.root), wide: true, text: f.text, aside: aside,
		edited: func() tea.Cmd { return f.edited(m) },
		note:   note, failed: failed,
		list: &popupList{count: n, item: func(i int) listItem { return listItem{draw: m.finderItem(f, i)} }, sel: &f.sel, top: &f.top,
			// Enter pressed before the list was narrowed goes only to what it
			// would have gone to: a move of the cursor since takes it back.
			moved: func() { f.waiting = false }},
		fixed: true, empty: empty,
		accept: func() tea.Cmd {
			if f.text.String() != f.query {
				f.waiting = true
				return nil
			}
			f.choose(m)
			return nil
		},
		acceptWords: "go",
	}
}

// choose takes the tab to the candidate under the cursor, and closes the
// finder; when the tab cannot go there, the finder says why and stays.
func (f *finderPopup) choose(m *Model) {
	if f.sel >= f.matched() {
		return
	}
	c := f.candidateAt(f.sel)
	if why := m.goFound(f.pane, filepath.Join(f.root, c.path), c.dir); why != "" {
		f.note = why
		return
	}
	m.closePopup()
}

// finderItem draws row i of the finder: the path under the root, its
// directories dim and its name in the color of its kind, the letters
// matched in the search's color.
func (m *Model) finderItem(f *finderPopup, i int) func(w int, sel bool) []line {
	return func(w int, sel bool) []line {
		c := f.candidateAt(i)
		bg := m.st.pop.GetBackground()
		if sel {
			bg = m.st.popSel.GetBackground()
		}
		on := func(st lipgloss.Style) lipgloss.Style { return st.Background(bg) }
		rs := []rune(c.disp)
		var pos []int
		if f.query != "" {
			pos = fuzzy.Compile(f.query).Positions(c.disp)
			if pos == nil && m.dict != nil && isASCIIQuery(f.query) {
				pos = migemoPositions(m.matcher(f.query), c.disp)
			}
		}
		hits := map[int]bool{}
		for _, p := range pos {
			hits[p] = true
		}
		slash := strings.LastIndex(c.disp, "/")
		nameAt := len([]rune(c.disp[:slash+1]))
		kind := model.KindFile
		if c.dir {
			kind = model.KindDir
		}
		nameSt := m.kindStyle(model.Entry{Name: filepath.Base(c.path), Kind: kind})
		if sel {
			nameSt = nameSt.Bold(true)
		}
		shown := rs
		if c.dir {
			shown = append(slices.Clone(rs), '/')
		}
		// A path too long loses its start: the name is the part that tells.
		room := max(w-2, 1)
		first := 0
		for first < len(shown) && lipgloss.Width(string(shown[first:])) > room {
			first++
		}
		var l line
		l.add(on(m.st.pop), " ")
		if first > 0 {
			l.add(on(m.st.popNote), "…")
			first = min(first+1, len(shown))
		}
		for j := first; j < len(shown); j++ {
			st := on(m.st.popNote)
			switch {
			case hits[j]:
				st = on(m.st.match).Bold(true)
			case j >= nameAt:
				st = on(nameSt)
			}
			l.add(st, string(shown[j]))
		}
		l.pad(on(m.st.pop), w)
		return []line{l.cut(w)}
	}
}

// goFound takes p to the entry at path, which the finder found: a
// directory is entered, and a file shown in its directory with the cursor
// on it. In a tree, an entry under the tab's directory is shown in place,
// the directories down to it opened. It returns why it cannot go there,
// "" when it goes. An entry gone by then is told of when its directory is
// read.
func (m *Model) goFound(p *tab, path string, isDir bool) string {
	if p.tree && path != p.path && inside(path, p.path) {
		return m.revealIn(p, path, isDir)
	}
	m.log.Debug("found", logging.KeyPaths, path)
	if isDir {
		p.open(m.eng, path, "", p.path)
		return ""
	}
	dir := filepath.Dir(path)
	if dir != p.path {
		p.open(m.eng, dir, filepath.Base(path), p.path)
	}
	p.seek = path
	m.seekFound(p)
	return ""
}

// revealIn opens in p's tree every directory from the tab's own down to
// the entry at path, the entry itself when it is a directory, and puts the
// cursor on it once they are read. It is refused where a tab may keep no
// more directories open.
func (m *Model) revealIn(p *tab, path string, isDir bool) string {
	if p.stillReading() {
		return "still reading " + m.shownPath(p.path)
	}
	if !p.showHidden {
		rel, _ := filepath.Rel(p.path, path)
		for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
			if hiddenName(row{Entry: model.Entry{Name: part}, left: leftByBB(part)}) {
				return name.Display(part) + " is hidden in this tab"
			}
		}
	}
	last := filepath.Dir(path)
	if isDir {
		last = path
	}
	var need []string
	for d := last; d != p.path; d = filepath.Dir(d) {
		if p.opened[d] == nil {
			need = append(need, d)
		}
	}
	// Until they are read, the directories opened are taken to be on the
	// volume of the nearest one open above them, as openIn takes them.
	vol := p.vol
	for d := last; ; d = filepath.Dir(d) {
		if l := p.listingAt(d); l != nil {
			vol = l.vol
			break
		}
		if d == p.path {
			break
		}
	}
	network := 0
	for _, d := range p.opened {
		if d.vol.Network {
			network++
		}
	}
	switch {
	case len(p.opened)+len(need) > maxOpenLocal:
		return fmt.Sprintf("that opens %d directories in this tab, past %d; fold some first", len(p.opened)+len(need), maxOpenLocal)
	case vol.Network && network+len(need) > maxOpenNetwork:
		return fmt.Sprintf("that opens %d directories on a network volume, past %d; fold some first", network+len(need), maxOpenNetwork)
	}
	p.eng = m.eng
	for _, dir := range slices.Backward(need) {
		d := &listing{view: m.newView(), path: dir, vol: vol, fresh: map[string]time.Time{}}
		d.gen = m.eng.Open(d.view, d.path)
		p.opened[d.path] = d
	}
	m.log.Debug("found", logging.KeyPaths, path, "unfolded", len(need))
	p.touched = true
	p.seek = path
	m.seekFound(p)
	return ""
}

// seekFound puts p's cursor on the entry the finder chose, once its row
// shows. Once every directory down to it is read without it, it is told of
// as gone; when one of them is no longer shown, as when it could not be
// read, it is given up on, the reason told by then.
func (m *Model) seekFound(p *tab) {
	if p.seek == "" {
		return
	}
	rs := p.rows()
	if i := slices.IndexFunc(rs, func(r row) bool { return !r.loading && !r.gone && r.path() == p.seek }); i >= 0 {
		p.moveTo(i)
		p.seek = ""
		return
	}
	for d := filepath.Dir(p.seek); ; d = filepath.Dir(d) {
		l := p.listingAt(d)
		if l == nil || !inside(d, p.path) {
			p.seek = ""
			return
		}
		if !l.loaded || l.reshown || l.partial {
			return
		}
		if d == p.path {
			break
		}
	}
	shown := name.Display(filepath.Base(p.seek))
	if d := p.listingAt(filepath.Dir(p.seek)); d != nil && slices.ContainsFunc(d.all, func(r row) bool { return r.Name == filepath.Base(p.seek) }) {
		m.line.Refuse(m.now(), shown+" is hidden in this tab")
	} else {
		m.line.Refuse(m.now(), shown+" is gone")
	}
	p.seek = ""
}

// finderDue is when the mark that turns while fd runs moves next; zero
// when the finder is not open or fd is done.
func (m *Model) finderDue(now time.Time) time.Time {
	f, ok := m.pop.(*finderPopup)
	if !ok || f.done {
		return time.Time{}
	}
	return now.Add(finderSpin)
}

// commas is n with its thousands set apart: 100,000.
func commas(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
