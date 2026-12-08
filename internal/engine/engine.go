// Package engine holds what tfx knows of the directories on screen, and is
// the one place that reads them. The screen asks it to open a directory
// for a view (a pane) and gets the result as an event; it never reads the
// disk itself, so a slow volume cannot stop the screen.
//
// Every open is given a generation, and a result reaches the screen only
// while its generation is the view's latest: a directory left before its
// read ends is never drawn. Reads run in the background, a few at a time
// for each kind of volume, and the directories on screen are watched for
// changes: through the system's notices on a local disk, by reading them
// again at an interval on a network volume, where notices do not always
// come.
//
// The engine does not import Bubble Tea. It sends its own events on a
// channel, and the screen turns them into messages, so that it can be
// tested without a terminal.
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

// NameLister is an FS that can read the names of a directory alone much
// faster than its entries: on a network volume, the engine sends them
// first, and the entries when they come.
type NameLister interface {
	ReadNames(ctx context.Context, path string) ([]model.Entry, error)
}

// FS is what the engine reads the disk through.
type FS interface {
	// ReadDir reads the entries of the directory at path, sorted by name.
	ReadDir(ctx context.Context, path string) ([]model.Entry, error)
	// Volume says what path is on.
	Volume(path string) (model.Volume, error)
	// Mounts are the volumes mounted, from the mount table, with sizes
	// asked only where no network volume can be reached: it returns even
	// when one does not answer.
	Mounts() ([]model.Volume, error)
	// Watch tells on changes of every change in the directory at path,
	// which has entries entries, until stop is called. An error means the
	// directory is read again at an interval instead.
	Watch(path string, entries int) (changes <-chan struct{}, stop func(), err error)
	// Identify says what is at path, without following a link.
	Identify(path string) (model.Identity, error)
	// Commit gives from the name to only when nothing is there, checked
	// in the same step; a file in the way is io/fs.ErrExist. CommitTemp
	// does it for a file the job wrote under a temporary name, in more
	// ways, which would not be safe for another file.
	Commit(from, to string) error
	CommitTemp(tmp, to string) error

	// The writes of the jobs. Each fails with io/fs.ErrExist rather than
	// replace what is there, and none removes more than one item.
	Exchange(a, b string) error
	Mkdir(path string) error
	Symlink(target, path string) error
	Readlink(path string) (string, error)
	Remove(path string) error
	Rmdir(path string) error
	RealPath(path string) (string, error)
	// CopyFile writes src to the new file tmp with what describes it,
	// telling progress of the bytes written; tmp is removed on failure.
	CopyFile(ctx context.Context, src, tmp string, progress func(int64)) (model.CopyResult, error)
	// CopyMeta copies what describes src to dst, as a directory gets it
	// once what is in it is written.
	CopyMeta(src, dst string) (model.CopyResult, error)
	// RemoveTree deletes path and what is in it, one item at a time,
	// never following a link; removed is told of each item deleted.
	RemoveTree(ctx context.Context, path string, removed func(path string, size int64)) error
	// XattrsKept reports whether every extended attribute of src that
	// holds content is on dst with the same value; false with the error
	// when they cannot be read.
	XattrsKept(src, dst string) (bool, error)
	// ReadHead reads at most n bytes from the start of the regular file
	// at path, following a link.
	ReadHead(ctx context.Context, path string, n int) ([]byte, error)
}

// Peek reads at most n bytes from the start of the file at path, for a
// preview or the viewer. It may take long on a slow volume: the screen
// calls it from a command.
func (e *Engine) Peek(ctx context.Context, path string, n int) ([]byte, error) {
	return e.fs.ReadHead(ctx, path, n)
}

// List reads the entries of the directory at path, sorted by name, for a
// preview of a zip's inside. It may take long: the screen calls it from a
// command.
func (e *Engine) List(ctx context.Context, path string) ([]model.Entry, error) {
	return e.fs.ReadDir(ctx, path)
}

// Mounts are the volumes mounted, for the list of volumes. It asks no
// network mount, but reads the mount table and may ask local volumes their
// sizes: the screen calls it from a command.
func (e *Engine) Mounts() ([]model.Volume, error) {
	return e.fs.Mounts()
}

// View is a place on screen that shows a directory, numbered by the
// caller: the left pane, the right pane.
type View int

// Event is the result of a read, for the view that asked for it.
type Event struct {
	// Job, when set, is a job's state, and the rest is empty.
	Job *Job
	// Find, when set, is what the finder found, and the rest is empty.
	Find *Finding

	View View
	// Gen is the open the result belongs to, as Open returned it. The
	// engine sends only results of a view's latest open, but one sent just
	// before an Open may still be in the channel: the screen drops an event
	// whose Gen is not the one its last Open returned.
	Gen uint64
	// Listing is the directory as read; its Path and Volume are set even
	// when Err is.
	Listing model.Listing
	Err     error
}

// The intervals at which the directories on screen that are not watched
// are read again: those on a network volume, where changes are not always
// announced, and those on a local disk the system would not watch. A
// network volume is read less often, to spare the server. They are
// constants: there is no right value that differs by person.
const (
	pollLocal   = time.Second
	pollNetwork = 3 * time.Second
)

// The most reads that run at once, for each kind of volume, so that a slow
// network volume never makes a local read wait.
const (
	maxLocalReads   = 8
	maxNetworkReads = 2
)

// priority orders the reads waiting for a kind of volume: what the user
// asked for, then the directories on screen read again.
type priority int

const (
	prioUser priority = iota
	prioPoll
	numPriorities
)

// Ticker makes the clock of the polls: a channel that ticks every d, and a
// function that stops it.
type Ticker func(d time.Duration) (<-chan time.Time, func())

// Options are what New needs besides the file system.
type Options struct {
	Log *slog.Logger
	// Ticker is the clock of the polls; real time when nil. Tests give one
	// they tick by hand.
	Ticker Ticker
	// Trash sends paths to the trash, by the command the config file
	// names. A failure names the paths it is about as *model.PathsError.
	// nil when none is set: a trash job then fails.
	Trash func(ctx context.Context, paths []string) error
	// Find lists everything under dir, the hidden files among them when
	// hidden is set, giving found what it lists as it comes until it ends
	// or ctx is done: paths under dir, as dir joined to the path, each
	// directory with a slash at its end. nil when there is no finder: a
	// find then ends at once with ErrNoFinder.
	Find func(ctx context.Context, dir string, hidden bool, found func(items []string)) error
	// Run is the run's ID, part of the names of the files the jobs write
	// for a moment, so that a file left by another run is never taken for
	// one of this run's.
	Run string
	// polled, when set, is called after each tick's reads are scheduled,
	// so that a test knows Idle will wait for them.
	polled func()
}

// Engine reads directories for views. Its methods may be called from any
// goroutine.
type Engine struct {
	fs  FS
	log *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc

	mu    sync.Mutex
	views map[View]*view
	holds map[string]*hold
	// work counts the reads queued or running; idle is closed when it
	// falls to 0, and made anew when it rises from 0.
	work int
	idle chan struct{}

	// gens numbers the opens and reads numbers the reads, across every
	// view, so that a view forgotten and opened again never takes an old
	// read for its own.
	gens, reads uint64

	local *limiter
	// network are the limiters of the network volumes, by mount point:
	// reads stuck on a mount that does not answer hold only its places.
	network   map[string]*limiter
	networkMu sync.Mutex

	events *queue
	stops  []func()

	ticker Ticker
	find   func(ctx context.Context, dir string, hidden bool, found func(items []string)) error
	// finding is the find running; nil when none is.
	finding *findRun

	run    string
	trash  func(ctx context.Context, paths []string) error
	jobs   map[uint64]*jobRun
	jobSeq uint64
	// running counts the jobs running, for Close to wait for.
	running sync.WaitGroup
}

// view is what the engine knows of a view.
type view struct {
	path string
	gen  uint64
	// vol is the volume of path, once a read has asked; nil before.
	vol *model.Volume
	// running is true while a read for the view is queued or running,
	// reading is that read's number, and again asks for one more when it
	// ends, at againPrio.
	running   bool
	reading   uint64
	again     bool
	againPrio priority
	cancel    context.CancelFunc
	// last is the result last sent, to send a poll's only when it changed.
	last    []model.Entry
	lastErr string
	sent    bool
	// listed says a result was sent for the open: names alone are sent
	// only before it, and not when the directory is read again.
	listed bool
	// watched is the path the system tells of changes in, and stopWatch
	// stops it; "" when none is. watching is true while a watch is being
	// set up.
	watched   string
	stopWatch func()
	watching  bool
}

// hold is a directory a file operation is changing.
type hold struct {
	n int
	// readDuring is true when a read of the directory ran while it was
	// held: it may show the directory half changed, so it is read again
	// once the hold ends.
	readDuring bool
}

// New starts an engine that reads through fsys. Close stops it.
func New(fsys FS, opt Options) *Engine {
	log := opt.Log
	if log == nil {
		log = logging.Discard()
	}
	ticker := opt.Ticker
	if ticker == nil {
		ticker = realTicker
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{
		fs:      fsys,
		log:     log,
		ctx:     ctx,
		cancel:  cancel,
		views:   map[View]*view{},
		holds:   map[string]*hold{},
		idle:    closedChan(),
		local:   newLimiter(maxLocalReads),
		network: map[string]*limiter{},
		events:  newQueue(ctx),
		run:     opt.Run,
		trash:   opt.Trash,
		ticker:  ticker,
		find:    opt.Find,
		jobs:    map[uint64]*jobRun{},
	}
	if e.run == "" {
		e.run = "0"
	}
	localTick, stopLocal := ticker(pollLocal)
	networkTick, stopNetwork := ticker(pollNetwork)
	e.stops = []func(){stopLocal, stopNetwork}
	go e.poll(localTick, networkTick, opt.polled)
	return e
}

// Close stops the engine: no read starts after it, and no event is sent.
// A read in a system call ends when the call does.
//
// The jobs running stop at their next step, and Close waits a while for
// them to remove what they were writing: a job in a step that does not
// end, as on a volume gone away, is not waited for past closeWait.
func (e *Engine) Close() {
	e.cancel()
	for _, stop := range e.stops {
		stop()
	}
	e.mu.Lock()
	for _, vw := range e.views {
		e.unwatch(vw)
	}
	e.mu.Unlock()
	done := make(chan struct{})
	go func() { e.running.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(closeWait):
		e.log.Warn("quit with jobs still running")
	}
}

// closeWait is how long Close waits for the jobs to stop.
const closeWait = 5 * time.Second

// Events is the channel the results come on, in the order they were made.
// It is never closed; it stops sending once the engine is closed.
func (e *Engine) Events() <-chan Event { return e.events.out }

// Open shows the directory at path in v, and returns the generation its
// results will carry. The first result of an open is always sent. A read
// still running for v is canceled and left behind: the new read starts at
// once, without waiting for it, since a read stuck in a system call on a
// network volume does not end when canceled. The read left behind is
// never sent.
func (e *Engine) Open(v View, path string) uint64 {
	path = filepath.Clean(path)
	e.mu.Lock()
	defer e.mu.Unlock()
	vw := e.views[v]
	if vw == nil {
		vw = &view{}
		e.views[v] = vw
	}
	e.gens++
	vw.gen = e.gens
	vw.path = path
	vw.vol = nil
	vw.last, vw.lastErr, vw.sent, vw.listed = nil, "", false, false
	e.detach(vw)
	e.schedule(v, vw, prioUser)
	return vw.gen
}

// Reload reads v's directory again, and sends the result even when
// nothing changed, as the user asked for it.
func (e *Engine) Reload(v View) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if vw := e.views[v]; vw != nil {
		vw.sent = false
		e.schedule(v, vw, prioUser)
	}
}

// Forget stops reading for v: a read still running is canceled, and its
// result and any later one are never sent.
func (e *Engine) Forget(v View) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if vw := e.views[v]; vw != nil {
		e.detach(vw)
		delete(e.views, v)
	}
}

// Hold marks dir as being changed by a file operation until the returned
// function is called. A read of dir, or of a directory under it, that runs
// while it is held may see it half changed, so the views showing dir or a
// directory under it read it again when the hold ends: a directory copied
// whole changes what is under its destination too, where a tree may show
// a directory open.
func (e *Engine) Hold(dir string) (release func()) {
	dir = filepath.Clean(dir)
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.holds[dir]
	if h == nil {
		h = &hold{}
		e.holds[dir] = h
	}
	h.n++
	for _, vw := range e.views {
		if under(vw.path, dir) && vw.running {
			h.readDuring = true
		}
	}
	var once sync.Once
	return func() { once.Do(func() { e.release(dir) }) }
}

func (e *Engine) release(dir string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.holds[dir]
	h.n--
	if h.n > 0 {
		return
	}
	delete(e.holds, dir)
	if !h.readDuring {
		return
	}
	for v, vw := range e.views {
		if under(vw.path, dir) {
			e.schedule(v, vw, prioPoll)
		}
	}
}

// under reports whether path is dir or a directory under it. Both are
// clean.
func under(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// Idle waits until no read is queued or running, or ctx ends. The events
// of the reads it waited for are in the channel by then. A read left
// behind counts until it ends. Tests wait with it instead of sleeping.
func (e *Engine) Idle(ctx context.Context) error {
	for {
		e.mu.Lock()
		ch := e.idle
		e.mu.Unlock()
		select {
		case <-ch:
			e.mu.Lock()
			done := e.work == 0
			e.mu.Unlock()
			if done {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// detach cancels the read running for vw and leaves it behind: its
// result is not vw's anymore, and a read for vw can start at once. e.mu is
// held.
func (e *Engine) detach(vw *view) {
	if vw.cancel != nil {
		vw.cancel()
	}
	vw.running, vw.again, vw.cancel = false, false, nil
	vw.reading = 0
	e.unwatch(vw)
}

// unwatch stops the watch of vw's directory. e.mu is held.
func (e *Engine) unwatch(vw *view) {
	if vw.stopWatch != nil {
		go vw.stopWatch()
	}
	vw.watched, vw.stopWatch, vw.watching = "", nil, false
}

// schedule starts a read for v, or asks for one more after the one
// running. e.mu is held.
func (e *Engine) schedule(v View, vw *view, p priority) {
	if e.ctx.Err() != nil {
		return
	}
	if vw.running {
		if !vw.again || p < vw.againPrio {
			vw.againPrio = p
		}
		vw.again = true
		return
	}
	vw.running = true
	e.reads++
	vw.reading = e.reads
	e.begin()
	ctx, cancel := context.WithCancel(e.ctx)
	vw.cancel = cancel
	go e.read(ctx, v, vw.reading, vw.gen, vw.path, vw.vol, p)
}

// networkLimiter is the limiter of the network volume mounted at mount.
func (e *Engine) networkLimiter(mount string) *limiter {
	e.networkMu.Lock()
	defer e.networkMu.Unlock()
	l, ok := e.network[mount]
	if !ok {
		l = newLimiter(maxNetworkReads)
		e.network[mount] = l
	}
	return l
}

// read reads path for v's open gen, and sends the result if gen is still
// v's latest.
func (e *Engine) read(ctx context.Context, v View, id, gen uint64, path string, vol *model.Volume, p priority) {
	if vol == nil {
		// fs.Volume looks only at the mount table and local volumes, so a
		// mount that does not answer does not hold it.
		got, err := e.fs.Volume(path)
		if err != nil {
			// Taken as local: the read that follows says what is wrong.
			e.log.Debug("volume unknown", logging.KeyDir, path, logging.KeyErr, err.Error())
		}
		vol = &got
	}
	lim := e.local
	if vol.Network {
		lim = e.networkLimiter(vol.MountPoint)
	}
	var entries []model.Entry
	err := lim.acquire(ctx, p)
	start := time.Now()
	if err == nil {
		e.noteRead(path)
		if nl, ok := e.fs.(NameLister); ok && vol.Network && p == prioUser {
			// The names first, where the rest takes a call per entry.
			if names, nerr := nl.ReadNames(ctx, path); nerr == nil {
				e.partial(v, id, gen, path, vol, names, start)
			}
		}
		entries, err = e.fs.ReadDir(ctx, path)
		lim.release()
	}
	e.log.Debug("read", logging.KeyDir, path, logging.KeyEntries, len(entries), logging.KeyFS, vol.FSType,
		logging.KeyDurationMS, time.Since(start).Milliseconds(), logging.KeyErr, errString(err))
	e.finish(v, id, gen, path, vol, entries, err, p, start)
}

// partial sends the names of a read still running, when it is still
// wanted and nothing was sent for its open yet. It is not kept: changes
// are told from the whole listing that follows.
func (e *Engine) partial(v View, id, gen uint64, path string, vol *model.Volume, names []model.Entry, readAt time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	vw := e.views[v]
	if vw == nil || vw.reading != id || vw.gen != gen || vw.listed || e.ctx.Err() != nil {
		return
	}
	e.events.push(Event{View: v, Gen: gen, Listing: model.Listing{Path: path, Volume: *vol, Entries: names, ReadAt: readAt, Partial: true}})
}

// noteRead marks a read of path that starts while path, or a directory
// above it, is held.
func (e *Engine) noteRead(path string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for dir, h := range e.holds {
		if under(path, dir) {
			h.readDuring = true
		}
	}
}

// finish sends a read's result when it is still wanted, and starts the
// read asked for while it ran.
func (e *Engine) finish(v View, id, gen uint64, path string, vol *model.Volume, entries []model.Entry, err error, p priority, readAt time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.ended()
	vw := e.views[v]
	if vw == nil || vw.reading != id {
		// The read was left behind: the view was forgotten or opened
		// another directory while it ran.
		return
	}
	if vw.gen == gen && e.ctx.Err() == nil {
		vw.vol = vol
		// The entries are compared with the next read's from a copy, made
		// before the event is sent: the screen owns the entries it gets,
		// and may sort them at once.
		var kept []model.Entry
		if err == nil {
			kept = slices.Clone(entries)
		}
		if e.changed(vw, entries, err) || p == prioUser || !vw.sent {
			ev := Event{View: v, Gen: gen, Listing: model.Listing{Path: path, Volume: *vol, Entries: entries, ReadAt: readAt}, Err: err}
			if err != nil {
				ev.Listing.Entries = nil
			}
			e.events.push(ev)
			vw.sent, vw.listed = true, true
		}
		if err != nil {
			vw.last, vw.lastErr = nil, err.Error()
		} else {
			vw.last, vw.lastErr = kept, ""
		}
		if err != nil {
			// A watch can die without a word (its directory replaced): a
			// read that fails hands the directory to the polls, and the
			// next read that succeeds watches it again.
			e.unwatch(vw)
		}
		if err == nil && !vol.Network && vw.watched != path && !vw.watching {
			e.unwatch(vw)
			vw.watching = true
			e.begin()
			go e.watch(v, gen, path, len(entries))
		}
	}
	vw.running = false
	vw.cancel = nil
	if vw.again {
		vw.again = false
		e.schedule(v, vw, vw.againPrio)
	}
}

// begin counts work that Idle waits for. e.mu is held.
func (e *Engine) begin() {
	if e.work == 0 {
		e.idle = make(chan struct{})
	}
	e.work++
}

// ended counts a read as ended, after any read it started, and wakes Idle
// when no work is left. e.mu is held.
func (e *Engine) ended() {
	e.work--
	if e.work == 0 {
		close(e.idle)
	}
}

// changed reports whether a read differs from the last one sent for vw.
func (e *Engine) changed(vw *view, entries []model.Entry, err error) bool {
	if err != nil {
		return err.Error() != vw.lastErr
	}
	return vw.lastErr != "" || !slices.EqualFunc(vw.last, entries, sameEntry)
}

func sameEntry(a, b model.Entry) bool {
	return a.Name == b.Name && a.Kind == b.Kind && a.Size == b.Size && a.ModTime.Equal(b.ModTime) && a.Perm == b.Perm && a.Inode == b.Inode
}

// watch sets up the watch of path for v's open gen, and reads it again at
// every change told until the watch is stopped. When the system will not
// watch it, the polls read it.
func (e *Engine) watch(v View, gen uint64, path string, entries int) {
	changes, stop, err := e.fs.Watch(path, entries)
	e.mu.Lock()
	vw := e.views[v]
	current := vw != nil && vw.gen == gen && vw.watching && e.ctx.Err() == nil
	if current {
		vw.watching = false
		if err == nil {
			vw.watched, vw.stopWatch = path, stop
			// What changed between the read and the start of the watch is
			// told by no notice: one more read covers it.
			e.schedule(v, vw, prioPoll)
		}
	}
	e.ended()
	e.mu.Unlock()
	if err != nil {
		e.log.Debug("not watched; polled", logging.KeyDir, path, logging.KeyErr, err.Error())
		return
	}
	if !current {
		stop()
		return
	}
	for {
		select {
		case <-e.ctx.Done():
			return
		case _, ok := <-changes:
			e.mu.Lock()
			vw := e.views[v]
			if vw == nil || vw.gen != gen || vw.watched != path {
				e.mu.Unlock()
				return
			}
			if !ok {
				// The watch ended by itself (the directory went): the polls
				// read it from now, and a read that succeeds watches it
				// again.
				e.unwatch(vw)
			}
			e.schedule(v, vw, prioPoll)
			e.mu.Unlock()
			if !ok {
				return
			}
		}
	}
}

// Rename renames the entry from in dir to to, as policy decides, and
// always exclusively: never onto another file, even one put there while
// it runs. It logs the rename with its paths, and reads dir again for
// the views that show it or a directory under it. It runs on the caller's goroutine, which the
// screen keeps apart from its own.
func (e *Engine) Rename(dir, from, to string) error {
	if err := policy.CheckName(to); err != nil {
		return err
	}
	src, dst := filepath.Join(dir, from), filepath.Join(dir, to)
	release := e.Hold(dir)
	err := e.rename(src, dst)
	release()
	if err != nil {
		e.log.Error("rename failed", logging.KeyOp, "rename", logging.KeyPaths, src, logging.KeyTo, dst, logging.KeyErr, err.Error())
		return err
	}
	e.log.Info("renamed", logging.KeyOp, "rename", logging.KeyPaths, src, logging.KeyTo, dst)
	e.mu.Lock()
	defer e.mu.Unlock()
	for v, vw := range e.views {
		if under(vw.path, filepath.Clean(dir)) {
			e.schedule(v, vw, prioUser)
		}
	}
	return nil
}

func (e *Engine) rename(src, dst string) error {
	sid, err := e.fs.Identify(src)
	if err != nil {
		return err
	}
	did, err := e.fs.Identify(dst)
	if err != nil {
		return err
	}
	from, to := filepath.Base(src), filepath.Base(dst)
	if err := policy.Rename(from, to, sid, did); err != nil {
		return fmt.Errorf("%s: %w", to, err)
	}
	err = e.fs.Commit(src, dst)
	switch {
	case errors.Is(err, fs.ErrExist) && policy.Respelled(from, to) && did.Exists:
		return policy.ErrSpelling
	case errors.Is(err, fs.ErrExist):
		// Made there since it was looked at.
		return fmt.Errorf("%s: %w", to, policy.ErrExists)
	}
	return err
}

// poll reads the directories on screen that are not watched again at each
// tick of their kind of volume. A view whose read is still running is
// skipped, and one whose volume is not known yet waits for its first read.
func (e *Engine) poll(localTick, networkTick <-chan time.Time, polled func()) {
	for {
		var network bool
		select {
		case <-e.ctx.Done():
			return
		case <-localTick:
		case <-networkTick:
			network = true
		}
		e.mu.Lock()
		for v, vw := range e.views {
			if vw.running || vw.vol == nil || vw.vol.Network != network || vw.watched != "" || vw.watching {
				continue
			}
			e.schedule(v, vw, prioPoll)
		}
		e.mu.Unlock()
		if polled != nil {
			polled()
		}
	}
}

func realTicker(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

func closedChan() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
