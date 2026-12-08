package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/policy"
)

// A job is a file operation the user asked for: a copy, a move, a delete
// or a new directory. It runs in the background, tells of its progress as
// events, and asks the screen when a file is where it would put one.
//
// Every rule here keeps a file from being lost in a way the user did not
// decide: a file is written under a temporary name and given its own only
// if nothing took it meanwhile; a file is replaced only after it is
// checked to be the one the user saw; a source is deleted only once all
// of it is copied, and only the files unchanged since; a step whose
// outcome is not known is left as it is and told of.

// JobKind is what a job does.
type JobKind int

const (
	JobCopy JobKind = iota
	JobMove
	JobDelete
	JobMkdir
	JobTrash
	// JobExtract copies the inside of a zip, its one source, to a new
	// directory named As.
	JobExtract
)

func (k JobKind) String() string {
	return [...]string{"copy", "move", "delete", "mkdir", "trash", "extract"}[k]
}

// JobSpec is a job asked for: its kind, its sources as absolute paths, and
// the directory a copy or a move goes to, or the directory mkdir makes.
type JobSpec struct {
	Kind    JobKind
	Sources []string
	Dest    string
	// As is the name an extract gives its source in Dest.
	As string
}

// JobState is where a job is, as its events tell.
type JobState int

const (
	// JobWaiting waits for a job that writes where it does to end.
	JobWaiting JobState = iota
	JobRunning
	// JobAsking waits for the answer to its question.
	JobAsking
	JobDone
	// JobStopped was stopped by the user.
	JobStopped
	// JobUnsure stopped at a step whose outcome is not known; Notes say
	// what is at the source and the destination now.
	JobUnsure
)

func (s JobState) String() string {
	return [...]string{"waiting", "running", "asking", "done", "stopped", "unsure"}[s]
}

// Job is a job as an event tells of it: a copy, so that the screen owns
// it.
type Job struct {
	ID    uint64
	Spec  JobSpec
	State JobState
	// Bytes and Total are the bytes written and to write; Items and
	// ItemsTotal the items done and to do.
	Bytes, Total      int64
	Items, ItemsTotal int
	// Current is the item being worked on.
	Current string
	// Failed are the sources, as given in Spec, that failed, with why;
	// Retry runs the job again for them.
	Failed []Failure
	// Notes are what the user is to know of the outcome: what was kept
	// and why, what was not copied.
	Notes []string
	// Question is set while the job is JobAsking.
	Question *Question
}

// Ended reports whether the job is over.
func (j Job) Ended() bool { return j.State >= JobDone }

// Failure is a source that failed, and why.
type Failure struct {
	Source string
	Err    error
}

// Question asks what to do with a file at Dst, where Src would go. DstWas
// is what the user is shown of it: a replace goes on only if the file
// there is still that one.
type Question struct {
	Src, Dst string
	SrcWas   model.Identity
	DstWas   model.Identity
	answer   chan Answer
}

// Answer is what the user decides for a file in the way.
type Answer int

const (
	Skip Answer = iota
	Overwrite
	KeepBoth
	StopJob
)

// isUnsure reports whether err ends the job at a step whose outcome is not
// known.
func isUnsure(err error) bool { return errors.As(err, new(errUnsure)) }

// errStopped ends a job the user stopped.
var errStopped = errors.New("stopped")

// errUnsure ends a job at a step whose outcome is not known.
type errUnsure struct{ err error }

func (e errUnsure) Error() string { return e.err.Error() }
func (e errUnsure) Unwrap() error { return e.err }

// jobRun is a job while it runs.
type jobRun struct {
	e      *Engine
	ctx    context.Context
	cancel context.CancelFunc
	// lanes are the paths it writes in or takes from: two jobs whose lanes
	// meet do not run at once.
	lanes []string

	mu    sync.Mutex
	state Job
	// sent is when progress was last sent, to send it a few times a second.
	sent time.Time
	// tmp numbers the temporary names it makes.
	tmp int
	// network says whether a step on the destination's volume can end
	// without telling whether it took effect.
	network bool
	// running is true from its start to its end; e.mu guards it.
	running bool
	// lost are the sources whose content could not all be copied: a move
	// keeps them.
	lost []string
	// wrote is the name writeFile last gave a file.
	wrote string
}

// Start runs spec in the background and returns its ID. Its events come
// on Events with Job set.
func (e *Engine) Start(spec JobSpec) uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.jobSeq++
	ctx, cancel := context.WithCancel(e.ctx)
	j := &jobRun{e: e, ctx: ctx, cancel: cancel}
	j.state = Job{ID: e.jobSeq, Spec: spec, State: JobWaiting}
	j.lanes = append(j.lanes, filepath.Clean(spec.Dest))
	for _, s := range spec.Sources {
		j.lanes = append(j.lanes, filepath.Clean(s))
	}
	e.jobs[j.state.ID] = j
	e.log.Info("job", logging.KeyJob, j.state.ID, logging.KeyOp, spec.Kind.String(), logging.KeyPaths, strings.Join(spec.Sources, "\n"), logging.KeyTo, spec.Dest)
	e.startWaiting()
	e.sendJob(j, true)
	return j.state.ID
}

// startWaiting starts every waiting job whose lanes meet no running job's.
// e.mu is held.
func (e *Engine) startWaiting() {
	ids := make([]uint64, 0, len(e.jobs))
	for id := range e.jobs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		j := e.jobs[id]
		// The job's state is its own lock's, which is taken inside e.mu
		// and never the other way round.
		j.mu.Lock()
		waiting := j.state.State == JobWaiting
		j.mu.Unlock()
		if !waiting || j.running {
			continue
		}
		if slices.ContainsFunc(ids, func(o uint64) bool {
			oj := e.jobs[o]
			return o != id && oj.running && lanesMeet(j.lanes, oj.lanes)
		}) {
			continue
		}
		j.running = true
		j.mu.Lock()
		j.state.State = JobRunning
		j.mu.Unlock()
		e.running.Go(j.run)
	}
}

// lanesMeet reports whether a path of a is one of b, or inside or around
// one of them.
func lanesMeet(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x != "." && y != "." && (policy.Inside(x, y) || policy.Inside(y, x)) {
				return true
			}
		}
	}
	return false
}

// Stop stops job id at its next step, and removes what it was writing.
// A step that gives a file its name is let finish.
func (e *Engine) Stop(id uint64) {
	e.mu.Lock()
	j := e.jobs[id]
	e.mu.Unlock()
	if j != nil {
		j.cancel()
	}
}

// Answer answers the question job id asks.
func (e *Engine) Answer(id uint64, a Answer) {
	e.mu.Lock()
	j := e.jobs[id]
	e.mu.Unlock()
	if j == nil {
		return
	}
	j.mu.Lock()
	q := j.state.Question
	j.mu.Unlock()
	if q != nil {
		select {
		case q.answer <- a:
		default:
		}
	}
}

// Retry runs job id again for the sources that failed, deciding every
// step anew, and returns the new job's ID; 0 when none failed.
func (e *Engine) Retry(id uint64) uint64 {
	e.mu.Lock()
	j := e.jobs[id]
	e.mu.Unlock()
	if j == nil {
		return 0
	}
	j.mu.Lock()
	spec := j.state.Spec
	spec.Sources = nil
	for _, f := range j.state.Failed {
		spec.Sources = append(spec.Sources, f.Source)
	}
	ended := j.state.Ended() && j.state.State == JobDone
	j.mu.Unlock()
	if !ended || len(spec.Sources) == 0 {
		return 0
	}
	return e.Start(spec)
}

// Jobs are the jobs, ended or not: an ended one stays until tfx quits,
// for the list of jobs and for a retry.
func (e *Engine) Jobs() []Job {
	e.mu.Lock()
	defer e.mu.Unlock()
	var js []Job
	for _, j := range e.jobs {
		j.mu.Lock()
		js = append(js, j.state)
		j.mu.Unlock()
	}
	slices.SortFunc(js, func(a, b Job) int { return int(a.ID) - int(b.ID) })
	return js
}

// sendJob sends the job's state; progress at most a few times a second,
// a change of state always.
func (e *Engine) sendJob(j *jobRun, always bool) {
	j.mu.Lock()
	if !always && time.Since(j.sent) < 100*time.Millisecond {
		j.mu.Unlock()
		return
	}
	j.sent = time.Now()
	st := j.state
	st.Failed = slices.Clone(st.Failed)
	st.Notes = slices.Clone(st.Notes)
	if st.Question != nil {
		q := *st.Question
		st.Question = &q
	}
	j.mu.Unlock()
	e.events.push(Event{Job: &st})
}

// update changes the job's state under its lock and sends it.
func (j *jobRun) update(always bool, f func(s *Job)) {
	j.mu.Lock()
	f(&j.state)
	j.mu.Unlock()
	j.e.sendJob(j, always)
}

// note adds a note to the job, logged at warn: something kept or left
// that the user should know of.
func (j *jobRun) note(format string, args ...any) {
	j.noteAt(slog.LevelWarn, format, args...)
}

// noteAt adds a note to the job, logged at level.
func (j *jobRun) noteAt(level slog.Level, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	j.e.log.Log(context.Background(), level, msg, logging.KeyJob, j.state.ID)
	j.update(true, func(s *Job) { s.Notes = append(s.Notes, msg) })
}

// run runs the job to its end.
func (j *jobRun) run() {
	e := j.e
	spec := j.state.Spec
	var holds []func()
	for _, d := range j.dirs() {
		holds = append(holds, e.Hold(d))
	}
	// A step may end without telling whether it took effect when a path
	// it acts on is on a network volume: where it writes, or a source it
	// takes away.
	at := []string{spec.Dest}
	if spec.Kind == JobMkdir {
		at = []string{filepath.Dir(spec.Dest)}
	}
	if spec.Kind == JobMove || spec.Kind == JobDelete {
		at = append(at, spec.Sources...)
	}
	for _, p := range at {
		if vol, err := e.fs.Volume(p); err == nil && vol.Network {
			j.network = true
		}
	}
	j.plan()
	end := JobDone
	items := spec.Sources
	switch spec.Kind {
	case JobMkdir:
		items = []string{spec.Dest}
	case JobTrash:
		items = nil
		j.trash()
		if j.ctx.Err() != nil {
			end = JobStopped
		}
	}
	for _, src := range items {
		if j.ctx.Err() != nil {
			end = JobStopped
			break
		}
		err := j.top(src)
		var unsure errUnsure
		switch {
		case err == nil:
		case errors.Is(err, errStopped), errors.Is(err, context.Canceled):
			end = JobStopped
		case errors.As(err, &unsure):
			end = JobUnsure
			j.reconcile(src, unsure.err)
		default:
			e.log.Error("job step failed", logging.KeyJob, j.state.ID, logging.KeyPaths, src, logging.KeyErr, err.Error(), logging.Stderr(err))
			j.update(true, func(s *Job) { s.Failed = append(s.Failed, Failure{Source: src, Err: err}) })
		}
		if end != JobDone {
			break
		}
	}
	for _, release := range holds {
		release()
	}
	e.log.Info("job ended", logging.KeyJob, j.state.ID, logging.KeyOp, spec.Kind.String(), "state", end.String(), "failed", len(j.state.Failed))
	j.update(true, func(s *Job) {
		s.State, s.Question, s.Current = end, nil, ""
	})
	e.mu.Lock()
	j.running = false
	for _, d := range j.dirs() {
		e.reread(d)
	}
	e.startWaiting()
	e.mu.Unlock()
	// Its context is let go of by the engine's: kept, an ended job would
	// hold on to it until tfx quits.
	j.cancel()
}

// dirs are the directories the job changes: the destination, and the
// directories of the sources a move or a delete takes from.
func (j *jobRun) dirs() []string {
	spec := j.state.Spec
	ds := []string{filepath.Clean(spec.Dest)}
	if spec.Kind == JobMkdir {
		ds = []string{filepath.Dir(filepath.Clean(spec.Dest))}
	}
	if spec.Kind == JobMove || spec.Kind == JobDelete || spec.Kind == JobTrash {
		for _, s := range spec.Sources {
			if d := filepath.Dir(s); !slices.Contains(ds, d) {
				ds = append(ds, d)
			}
		}
	}
	return ds
}

// plan counts the bytes and items to do, for the progress.
func (j *jobRun) plan() {
	var total int64
	items := 0
	var walk func(path string, depth int)
	walk = func(path string, depth int) {
		if j.ctx.Err() != nil || depth > maxDepth {
			return
		}
		id, err := j.e.fs.Identify(path)
		if err != nil || !id.Exists {
			return
		}
		items++
		if id.Kind != model.KindDir {
			total += id.Size
			return
		}
		es, err := j.e.fs.ReadDir(j.ctx, path)
		if err != nil {
			return
		}
		for _, en := range es {
			walk(filepath.Join(path, en.Name), depth+1)
		}
	}
	if k := j.state.Spec.Kind; k == JobCopy || k == JobMove || k == JobDelete || k == JobExtract {
		for _, s := range j.state.Spec.Sources {
			walk(s, 0)
		}
	}
	j.update(true, func(s *Job) { s.Total, s.ItemsTotal = total, items })
}

// maxDepth is the deepest a job goes into directories: past it a tree is
// taken to loop, through a mount or a link the system follows.
const maxDepth = 256

// top does the job for one source.
func (j *jobRun) top(src string) error {
	spec := j.state.Spec
	switch spec.Kind {
	case JobMkdir:
		err := j.e.fs.Mkdir(spec.Dest)
		if err == nil {
			j.e.log.Info("made", logging.KeyJob, j.state.ID, logging.KeyOp, "mkdir", logging.KeyPaths, spec.Dest)
		}
		return j.unsure(err)
	case JobDelete:
		return j.remove(src)
	}
	dstDir, err := j.e.fs.RealPath(spec.Dest)
	if err != nil {
		return err
	}
	// The source's own path, its directory's links resolved: a link to a
	// directory is copied as a link, never into itself.
	if real, err := j.e.fs.RealPath(filepath.Dir(src)); err == nil && policy.Inside(filepath.Join(real, filepath.Base(src)), dstDir) {
		return fmt.Errorf("%s %w", filepath.Base(src), policy.ErrIntoItself)
	}
	if spec.Kind == JobMove {
		return j.move(src, spec.Dest)
	}
	_, err = j.copy(src, spec.Dest, nil, 0)
	return err
}

// unsure turns an error that does not tell whether its step took effect
// into one that ends the job, on a network volume; elsewhere it is a
// failure as any other.
func (j *jobRun) unsure(err error) error {
	if err != nil && j.network && errors.Is(err, model.ErrMaybeDone) {
		return errUnsure{err}
	}
	return err
}

// copied is a source file a move copied, as it was: it is deleted only if
// it is still so.
type copied struct {
	path string
	was  model.Identity
	dir  bool
	// dst is where it was written.
	dst string
}

// copy copies src into the directory dstDir, deciding each step from what
// is there. A move passes done, to which every source written is added
// for the deletion after; a source not added stays. It reports whether
// src was put whole at the destination.
func (j *jobRun) copy(src, dstDir string, done *[]copied, depth int) (bool, error) {
	if depth > maxDepth {
		return false, fmt.Errorf("%s: deeper than %d directories", src, maxDepth)
	}
	if err := j.ctx.Err(); err != nil {
		return false, errStopped
	}
	fsys := j.e.fs
	name := filepath.Base(src)
	if depth == 0 && j.state.Spec.As != "" {
		name = j.state.Spec.As
		if name == "." || name == ".." || strings.ContainsRune(name, '/') {
			return false, fmt.Errorf("%q is not a name a directory can have here", name)
		}
	}
	dst := filepath.Join(dstDir, name)
	sid, err := fsys.Identify(src)
	if err != nil {
		return false, err
	}
	j.update(false, func(s *Job) { s.Current = src })
	for {
		did, err := fsys.Identify(dst)
		if err != nil {
			return false, j.unsure(err)
		}
		step, err := policy.Transfer(sid, did, false)
		if errors.Is(err, policy.ErrSpecial) {
			j.note("%s %v", src, err)
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
		switch {
		case sid.Kind == model.KindDir:
			made := false
			if step == policy.Write {
				err := fsys.Mkdir(dst)
				if errors.Is(err, fs.ErrExist) {
					continue // made there meanwhile: decide again
				}
				if err != nil {
					return false, j.unsure(err)
				}
				made = true
			}
			whole, err := j.copyDir(src, dst, done, depth)
			if made {
				res, merr := fsys.CopyMeta(src, dst)
				j.warnings(res)
				if merr != nil || res.Lost {
					// What the directory holds besides its files was
					// not copied: a move keeps it.
					whole = false
				}
			} else if done != nil && whole {
				// Merged into a directory there, whose own attributes
				// stay: a move keeps a source directory whose attributes
				// hold content.
				whole = j.keepsNoContent(src, dst)
			}
			j.update(false, func(s *Job) { s.Items++ })
			if whole && done != nil {
				*done = append(*done, copied{path: src, was: sid, dir: true, dst: dst})
			}
			return whole, err
		case step == policy.Ask:
			a, err := j.ask(src, dst, sid, did)
			if err != nil {
				return false, err
			}
			whole, err := j.writeFile(src, dst, sid, a, did)
			if whole && done != nil {
				*done = append(*done, copied{path: src, was: sid, dst: j.wrote})
			}
			return whole, err
		default:
			whole, err := j.writeFile(src, dst, sid, KeepBoth, model.Identity{})
			if errors.Is(err, errTaken) {
				continue
			}
			if whole && done != nil {
				*done = append(*done, copied{path: src, was: sid, dst: j.wrote})
			}
			return whole, err
		}
	}
}

// copyDir copies what is in the directory src into dst. It reports whether
// all of it was put there.
func (j *jobRun) copyDir(src, dst string, done *[]copied, depth int) (bool, error) {
	es, err := j.e.fs.ReadDir(j.ctx, src)
	if err != nil {
		return false, j.unsure(err)
	}
	whole := true
	for _, en := range es {
		w, err := j.copy(filepath.Join(src, en.Name), dst, done, depth+1)
		if err != nil {
			return false, err
		}
		whole = whole && w
	}
	return whole, nil
}

// errTaken says the destination was taken between the decision and the
// write: the step is decided again.
var errTaken = errors.New("taken meanwhile")

// writeFile writes the file or link src at dst. With KeepBoth, a file at
// dst is never touched: when dst was free and is taken meanwhile, it
// returns errTaken for the step to be decided again; when the user chose
// to keep both, the copy goes beside it under a free name. With Overwrite,
// the file at dst is replaced only if it is still dstWas. It reports
// whether src was written.
func (j *jobRun) writeFile(src, dst string, sid model.Identity, a Answer, dstWas model.Identity) (bool, error) {
	if a == Skip {
		j.update(true, func(s *Job) { s.Items++; s.Bytes += sid.Size })
		return false, nil
	}
	fsys := j.e.fs
	j.wrote = dst
	if sid.Kind == model.KindSymlink && a != Overwrite && !dstWas.Exists {
		// A link is made at its name at once, which fails when the name
		// is taken: no temporary name is needed.
		target, err := fsys.Readlink(src)
		if err != nil {
			return false, err
		}
		err = fsys.Symlink(target, dst)
		if errors.Is(err, fs.ErrExist) {
			return false, errTaken
		}
		if err != nil {
			return false, j.unsure(err)
		}
		j.update(false, func(s *Job) { s.Items++ })
		return true, nil
	}
	tmp, err := j.temp(src, filepath.Dir(dst), sid)
	if err != nil {
		return false, err
	}
	if j.ctx.Err() != nil {
		// Stopped once it was written: it is not given its name.
		j.discard(tmp)
		return false, errStopped
	}
	switch {
	case a == Overwrite:
		return j.replace(tmp, dst, dstWas, false)
	case dstWas.Exists:
		// Kept beside the file there, under the first free name.
		for i := 2; i < 1000; i++ {
			j.wrote = filepath.Join(filepath.Dir(dst), besideName(filepath.Base(dst), i))
			err := fsys.CommitTemp(tmp, j.wrote)
			if !errors.Is(err, fs.ErrExist) {
				return j.committed(tmp, err)
			}
		}
		j.discard(tmp)
		return false, fmt.Errorf("%s: no free name beside it", filepath.Base(dst))
	}
	err = fsys.CommitTemp(tmp, dst)
	if errors.Is(err, fs.ErrExist) {
		j.discard(tmp)
		return false, errTaken
	}
	return j.committed(tmp, err)
}

// committed ends the write of tmp whose commit returned err.
func (j *jobRun) committed(tmp string, err error) (bool, error) {
	if err != nil {
		if uerr := j.unsure(err); errors.As(uerr, new(errUnsure)) {
			return false, uerr
		}
		j.discard(tmp)
		return false, err
	}
	j.update(false, func(s *Job) { s.Items++ })
	return true, nil
}

// temp writes src under a temporary name in dir, and returns that name: a
// copy of a file's content, or a link that points where src does.
func (j *jobRun) temp(src, dir string, sid model.Identity) (string, error) {
	j.mu.Lock()
	j.tmp++
	tmp := filepath.Join(dir, fmt.Sprintf("%s%s-%d", TempPrefix, j.e.run, j.tmp))
	j.mu.Unlock()
	fsys := j.e.fs
	if sid.Kind == model.KindSymlink {
		target, err := fsys.Readlink(src)
		if err != nil {
			return "", err
		}
		return tmp, j.unsure(fsys.Symlink(target, tmp))
	}
	res, err := fsys.CopyFile(j.ctx, src, tmp, func(n int64) {
		j.update(false, func(s *Job) { s.Bytes += n })
	})
	if errors.Is(err, context.Canceled) {
		return "", errStopped
	}
	if err != nil {
		return "", j.unsure(err)
	}
	j.warnings(res)
	if res.Lost {
		j.mu.Lock()
		j.lost = append(j.lost, src)
		j.mu.Unlock()
	}
	return tmp, nil
}

// discard removes a temporary file no longer needed, and tells of it when
// it cannot.
func (j *jobRun) discard(tmp string) {
	if err := j.e.fs.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		j.note("%s was left: %v", tmp, err)
	}
}

func (j *jobRun) warnings(res model.CopyResult) {
	for _, w := range res.Warnings {
		j.note("%s", w)
	}
}

// replace puts tmp at dst in place of the file there, only if that file is
// still dstWas, the one the user chose to replace. The file replaced is
// kept until it is checked, and kept for good when it is not that one.
//
// tmp is a temporary file the job wrote, removed on failure; or, when
// source is true, the source of a move, which stays where it is on
// failure.
func (j *jobRun) replace(tmp, dst string, dstWas model.Identity, source bool) (bool, error) {
	fsys := j.e.fs
	drop := func() {
		if !source {
			j.discard(tmp)
		}
	}
	err := fsys.Exchange(tmp, dst)
	switch {
	case err == nil:
		// tmp's name now holds what was at dst.
		old, ierr := fsys.Identify(tmp)
		if ierr == nil && dstWas.Unchanged(old) {
			j.discard(tmp)
			j.e.log.Info("replaced", logging.KeyJob, j.state.ID, logging.KeyOp, "overwrite", logging.KeyPaths, dst)
			j.update(false, func(s *Job) { s.Items++ })
			return true, nil
		}
		kept := j.oldName(dst)
		if cerr := fsys.Commit(tmp, kept); cerr != nil {
			if uerr := j.unsure(cerr); isUnsure(uerr) {
				j.note("%s now has the new content; what it replaced was not the file you chose, and is at %s or %s", dst, tmp, kept)
				return false, uerr
			}
			kept = tmp
		}
		j.note("%s now has the new content; what it replaced was not the file you chose, and is kept as %s", dst, kept)
		return true, nil
	case !errors.Is(err, errors.ErrUnsupported):
		// Not known whether they were swapped: tmp's name may hold the
		// file that was at dst, so nothing is removed.
		if uerr := j.unsure(err); isUnsure(uerr) {
			return false, uerr
		}
		drop()
		return false, err
	}
	// No exchange: move what is at dst out of the way, check it, then
	// give tmp the name.
	kept := j.oldName(dst)
	if err := fsys.Commit(dst, kept); err != nil {
		if uerr := j.unsure(err); isUnsure(uerr) {
			return false, uerr
		}
		drop()
		if errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("%s: gone since you chose to replace it", filepath.Base(dst))
		}
		return false, j.unsure(err)
	}
	old, err := fsys.Identify(kept)
	if err != nil || !dstWas.Unchanged(old) {
		drop()
		j.putBack(kept, dst)
		return false, fmt.Errorf("%s: changed since you chose to replace it; nothing was replaced", filepath.Base(dst))
	}
	commit := fsys.CommitTemp
	if source {
		commit = fsys.Commit
	}
	if err := commit(tmp, dst); err != nil {
		if uerr := j.unsure(err); isUnsure(uerr) {
			j.note("%s is kept as %s", dst, kept)
			return false, uerr
		}
		drop()
		j.putBack(kept, dst)
		return false, fmt.Errorf("%s: %w", filepath.Base(dst), err)
	}
	if err := fsys.Remove(kept); err != nil {
		j.note("%s was replaced; what it held is kept as %s: %v", dst, kept, err)
	}
	j.e.log.Info("replaced", logging.KeyJob, j.state.ID, logging.KeyOp, "overwrite", logging.KeyPaths, dst)
	j.update(false, func(s *Job) { s.Items++ })
	return true, nil
}

// putBack gives kept its name dst again, never over a file put there
// meanwhile; it tells where the file is when it cannot.
func (j *jobRun) putBack(kept, dst string) {
	if err := j.e.fs.Commit(kept, dst); err != nil {
		j.note("%s is kept as %s: %v", dst, kept, err)
	}
}

// oldName is a name in dst's directory for a file being replaced, which
// only this run makes.
func (j *jobRun) oldName(dst string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.tmp++
	return filepath.Join(filepath.Dir(dst), fmt.Sprintf("%s%s-%d", OldPrefix, j.e.run, j.tmp))
}

// besideName is name with " (i)" before its extension, for a copy kept
// beside a file of the same name.
func besideName(name string, i int) string {
	ext := filepath.Ext(name)
	if ext == name {
		ext = ""
	}
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
}

// ask asks the user what to do with the file at dst, and waits for the
// answer or the job's end.
func (j *jobRun) ask(src, dst string, sid, did model.Identity) (Answer, error) {
	q := &Question{Src: src, Dst: dst, SrcWas: sid, DstWas: did, answer: make(chan Answer, 1)}
	j.update(true, func(s *Job) { s.State, s.Question = JobAsking, q })
	var a Answer
	select {
	case a = <-q.answer:
	case <-j.ctx.Done():
		a = StopJob
	}
	j.update(true, func(s *Job) { s.State, s.Question = JobRunning, nil })
	if a == StopJob {
		return 0, errStopped
	}
	return a, nil
}

// move moves src into dstDir: by a rename on one volume, by a copy and a
// deletion across volumes.
func (j *jobRun) move(src, dstDir string) error {
	fsys := j.e.fs
	sid, err := fsys.Identify(src)
	if err != nil {
		return err
	}
	ddir, err := fsys.Identify(dstDir)
	if err != nil {
		return err
	}
	if sid.Exists && ddir.Exists && sid.Dev == ddir.Dev {
		err := j.renameInto(src, dstDir, 0)
		if !errors.Is(err, model.ErrCrossDevice) {
			return err
		}
	}
	var done []copied
	whole, err := j.copy(src, dstDir, &done, 0)
	if err != nil {
		return err
	}
	j.mu.Lock()
	lost := slices.Clone(j.lost)
	j.mu.Unlock()
	if !whole || len(lost) > 0 {
		for _, l := range lost {
			j.note("%s is kept: an extended attribute that holds content could not be copied", l)
		}
		if !whole {
			j.note("%s is kept: not all of it was moved", src)
		}
		return j.deleteCopied(done, lost)
	}
	return j.deleteCopied(done, nil)
}

// renameInto moves src into dstDir on one volume, deciding each step as a
// copy does: a directory onto a directory goes item by item, and the
// emptied source directory is removed.
func (j *jobRun) renameInto(src, dstDir string, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("%s: deeper than %d directories", src, maxDepth)
	}
	if j.ctx.Err() != nil {
		return errStopped
	}
	fsys := j.e.fs
	name := filepath.Base(src)
	dst := filepath.Join(dstDir, name)
	j.update(false, func(s *Job) { s.Current = src })
	for {
		// A name taken between the check and the commit sends it round
		// again; a stop still ends it.
		if j.ctx.Err() != nil {
			return errStopped
		}
		sid, err := fsys.Identify(src)
		if err != nil {
			return err
		}
		did, err := fsys.Identify(dst)
		if err != nil {
			return j.unsure(err)
		}
		step, err := policy.Transfer(sid, did, false)
		if errors.Is(err, policy.ErrSpecial) && !did.Exists {
			step, err = policy.Write, nil // a rename takes a pipe as well
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		switch step {
		case policy.Write:
			err := fsys.Commit(src, dst)
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			if err == nil {
				j.e.log.Info("moved", logging.KeyJob, j.state.ID, logging.KeyOp, "move", logging.KeyPaths, src, logging.KeyTo, dst)
				j.update(false, func(s *Job) { s.Items++; s.Bytes += sid.Size })
			}
			return j.unsure(err)
		case policy.Merge:
			es, err := fsys.ReadDir(j.ctx, src)
			if err != nil {
				return err
			}
			for _, en := range es {
				if err := j.renameInto(filepath.Join(src, en.Name), dst, depth+1); err != nil {
					return err
				}
			}
			if !j.keepsNoContent(src, dst) {
				return nil
			}
			if err := fsys.Rmdir(src); err != nil {
				j.note("%s is kept: %v", src, err)
			}
			return nil
		default: // Ask
			a, err := j.ask(src, dst, sid, did)
			if err != nil {
				return err
			}
			switch a {
			case Skip:
				j.update(true, func(s *Job) { s.Items++ })
				return nil
			case KeepBoth:
				for i := 2; i < 1000; i++ {
					err := fsys.Commit(src, filepath.Join(dstDir, besideName(name, i)))
					if !errors.Is(err, fs.ErrExist) {
						return j.unsure(err)
					}
				}
				return fmt.Errorf("%s: no free name beside it", name)
			}
			// Overwrite: the source itself is what replaces dst.
			ok, err := j.replace(src, dst, did, true)
			if err == nil && !ok {
				return fmt.Errorf("%s: not moved", name)
			}
			return err
		}
	}
}

// keepsNoContent reports whether the source dir, its files moved out of
// it, can be removed without losing an extended attribute that holds
// content: whether all of those are on dst, where it went. It tells of it
// when not.
func (j *jobRun) keepsNoContent(dir, dst string) bool {
	kept, err := j.e.fs.XattrsKept(dir, dst)
	switch {
	case err != nil:
		j.note("%s is kept: its extended attributes could not be read: %v", dir, err)
	case !kept:
		j.note("%s is kept: it has extended attributes that were not moved", dir)
	}
	return kept && err == nil
}

// deleteCopied deletes the sources a move copied, deepest first, each only
// if it is still as it was when copied: a file written to meanwhile, as a
// download, stays, as does one whose extended attributes changed since.
// keep are sources not to delete.
//
// A file is first moved to a name only this run makes, never over a file,
// and checked there: a file put at its name by another program between
// the check and the deletion would otherwise be deleted unseen. One that
// is not the file copied goes back to its name.
func (j *jobRun) deleteCopied(done []copied, keep []string) error {
	fsys := j.e.fs
	for _, c := range done {
		if slices.Contains(keep, c.path) || slices.ContainsFunc(keep, func(k string) bool { return policy.Inside(c.path, k) }) {
			continue
		}
		if c.dir {
			if !j.keepsNoContent(c.path, c.dst) {
				continue
			}
			if err := fsys.Rmdir(c.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				if uerr := j.unsure(err); isUnsure(uerr) {
					return uerr
				}
				j.note("%s is kept: %v", c.path, err)
			}
			continue
		}
		if now, err := fsys.Identify(c.path); err != nil || !c.was.Unchanged(now) {
			j.note("%s is kept: it changed while it was copied", c.path)
			continue
		}
		aside := j.oldName(c.path)
		if err := fsys.Commit(c.path, aside); err != nil {
			if uerr := j.unsure(err); isUnsure(uerr) {
				return uerr
			}
			j.note("%s is kept: %v", c.path, err)
			continue
		}
		moved, err := fsys.Identify(aside)
		if err != nil || !c.was.Unchanged(moved) {
			j.putBack(aside, c.path)
			j.note("%s is kept: it changed while it was copied", c.path)
			continue
		}
		if kept, err := fsys.XattrsKept(aside, c.dst); err != nil || !kept {
			j.putBack(aside, c.path)
			j.note("%s is kept: its extended attributes changed while it was copied", c.path)
			continue
		}
		if err := fsys.Remove(aside); err != nil {
			if uerr := j.unsure(err); isUnsure(uerr) {
				j.note("%s may still be there as %s", c.path, aside)
				return uerr
			}
			j.putBack(aside, c.path)
			j.note("%s is kept: %v", c.path, err)
		}
	}
	return nil
}

// remove deletes path: a file or link, or a directory and what is in it,
// one item at a time, never following a link out of it.
func (j *jobRun) remove(path string) error {
	if j.ctx.Err() != nil {
		return errStopped
	}
	j.update(false, func(s *Job) { s.Current = path })
	err := j.e.fs.RemoveTree(j.ctx, path, func(p string, size int64) {
		j.e.log.Info("deleted", logging.KeyJob, j.state.ID, logging.KeyOp, "delete", logging.KeyPaths, p)
		j.update(false, func(s *Job) { s.Items++; s.Bytes += size })
	})
	if errors.Is(err, context.Canceled) {
		return errStopped
	}
	return j.unsure(err)
}

// trash sends the sources to the trash by the command set, all at once:
// the command decides how. A source still there after the command ends
// well failed too, so that a command that did nothing is not taken for
// one that worked.
func (j *jobRun) trash() {
	e := j.e
	spec := j.state.Spec
	fail := func(path string, err error) {
		e.log.Error("trash failed", logging.KeyJob, j.state.ID, logging.KeyOp, "trash", logging.KeyPaths, path, logging.KeyErr, err.Error(), logging.Stderr(err))
		j.update(true, func(s *Job) { s.Failed = append(s.Failed, Failure{Source: path, Err: err}) })
	}
	if e.trash == nil {
		for _, p := range spec.Sources {
			fail(p, errors.New("no trash command is set"))
		}
		return
	}
	j.update(true, func(s *Job) { s.Current = spec.Sources[0] })
	err := e.trash(j.ctx, spec.Sources)
	failedPaths := map[string]error{}
	var visit func(err error)
	visit = func(err error) {
		if errs, ok := err.(interface{ Unwrap() []error }); ok {
			for _, e := range errs.Unwrap() {
				visit(e)
			}
		} else if pe, ok := errors.AsType[*model.PathsError](err); ok {
			for _, p := range pe.Paths {
				failedPaths[p] = pe.Err
			}
		} else if err != nil {
			for _, p := range spec.Sources {
				failedPaths[p] = err
			}
		}
	}
	visit(err)
	for _, p := range spec.Sources {
		if ferr, ok := failedPaths[p]; ok {
			fail(p, ferr)
			continue
		}
		if id, ierr := e.fs.Identify(p); ierr != nil || id.Exists {
			fail(p, errors.New("still there after the trash command"))
			continue
		}
		e.log.Info("trashed", logging.KeyJob, j.state.ID, logging.KeyOp, "trash", logging.KeyPaths, p)
		j.update(false, func(s *Job) { s.Items++ })
	}
}

// reconcile tells what is at the source and the destination after a step
// whose outcome is not known, touching nothing.
func (j *jobRun) reconcile(src string, err error) {
	fsys := j.e.fs
	say := func(path string) string {
		id, ierr := fsys.Identify(path)
		switch {
		case ierr != nil:
			return path + " cannot be looked at: " + ierr.Error()
		case !id.Exists:
			return path + " is not there"
		}
		return fmt.Sprintf("%s is there, %d bytes", path, id.Size)
	}
	dst := filepath.Join(j.state.Spec.Dest, filepath.Base(src))
	// An outcome not known is a failure of what the user asked for.
	j.noteAt(slog.LevelError, "not known whether a step took effect (%v): %s; %s. Nothing was cleaned up", err, say(src), say(dst))
}

// reread reads dir again for the views that show it or a directory under
// it. e.mu is held.
func (e *Engine) reread(dir string) {
	for v, vw := range e.views {
		if under(vw.path, filepath.Clean(dir)) {
			e.schedule(v, vw, prioUser)
		}
	}
}

// The prefixes of the names tfx gives files it is writing and files it is
// replacing, followed by the run's ID: the screen marks those another run
// left, and hides this run's.
const (
	TempPrefix = ".tfx-tmp-"
	OldPrefix  = ".tfx-old-"
)
