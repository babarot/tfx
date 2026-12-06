package engine

import (
	"context"
	"errors"
	"hash/fnv"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	bbfs "github.com/babarot/tfx/internal/fs"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/policy"
)

// fakeFS is a made-up file system: directories by path, a volume for
// each, and gates that hold a directory's reads until the test opens them.
type fakeFS struct {
	mu      sync.Mutex
	dirs    map[string][]model.Entry
	errs    map[string]error
	network map[string]bool
	gates   map[string]chan struct{}
	// reads counts the reads of each path; running and most count the
	// reads in ReadDir now and the most there were at once, by network.
	reads   map[string]int
	running map[bool]int
	most    map[bool]int
	// started is told the path of every read that enters ReadDir.
	started chan string
	// stuck are paths whose reads wait for their gate even when canceled,
	// as a system call on a network volume that does not answer.
	stuck map[string]bool
	// watchable are the paths Watch accepts; the others are refused, and
	// polled. watches are the live watches by path, stopped the stopped
	// ones.
	watchable map[string]bool
	watches   map[string]chan struct{}
	stopped   map[string]int
	// noExclusive makes Commit unsupported, as on a volume
	// without it. Names are found without regard to case, as on APFS.
	noExclusive bool
	// caseExclusive makes Commit refuse a change of case alone,
	// as a volume might whose exclusive rename sees the file itself there.
	caseExclusive bool
}

func newFakeFS() *fakeFS {
	return &fakeFS{
		dirs: map[string][]model.Entry{}, errs: map[string]error{}, network: map[string]bool{},
		gates: map[string]chan struct{}{}, reads: map[string]int{}, running: map[bool]int{}, most: map[bool]int{},
		started: make(chan string, 100), stuck: map[string]bool{},
		watchable: map[string]bool{}, watches: map[string]chan struct{}{}, stopped: map[string]int{},
	}
}

func (f *fakeFS) set(path string, names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	es := make([]model.Entry, len(names))
	for i, n := range names {
		es[i] = model.Entry{Name: n, Kind: model.KindFile}
	}
	f.dirs[path] = es
	delete(f.errs, path)
}

// gate makes the reads of path wait until the returned function is called.
func (f *fakeFS) gate(path string) (open func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan struct{})
	f.gates[path] = ch
	return sync.OnceFunc(func() { close(ch) })
}

func (f *fakeFS) ReadDir(ctx context.Context, path string) ([]model.Entry, error) {
	f.mu.Lock()
	net := f.network[path]
	f.reads[path]++
	f.running[net]++
	f.most[net] = max(f.most[net], f.running[net])
	gate := f.gates[path]
	stuck := f.stuck[path]
	f.mu.Unlock()
	f.started <- path
	defer func() {
		f.mu.Lock()
		f.running[net]--
		f.mu.Unlock()
	}()
	if gate != nil && stuck {
		<-gate
	} else if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.errs[path]; err != nil {
		return nil, err
	}
	es, ok := f.dirs[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return slices.Clone(es), nil
}

func (f *fakeFS) Mounts() ([]model.Volume, error) {
	return []model.Volume{{MountPoint: "/", FSType: "apfs"}}, nil
}

func (f *fakeFS) Volume(path string) (model.Volume, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.network[path] {
		// The first directory is the mount point.
		mount := "/" + strings.SplitN(strings.TrimPrefix(path, "/"), "/", 2)[0]
		return model.Volume{Network: true, FSType: "smbfs", MountPoint: mount}, nil
	}
	return model.Volume{FSType: "apfs"}, nil
}

func (f *fakeFS) Watch(path string, entries int) (<-chan struct{}, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.watchable[path] {
		return nil, nil, errors.New("not watched")
	}
	ch := make(chan struct{}, 1)
	f.watches[path] = ch
	return ch, sync.OnceFunc(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.stopped[path]++
		if f.watches[path] == ch {
			delete(f.watches, path)
			close(ch)
		}
	}), nil
}

// notify tells the watch of path that something changed, and reports
// whether one was live.
func (f *fakeFS) notify(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.watches[path]
	if ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return ok
}

// end ends the watch of path by itself, as when the directory goes.
func (f *fakeFS) end(t *testing.T, path string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.watches[path]
	if !ok {
		t.Fatalf("no watch of %s", path)
	}
	delete(f.watches, path)
	close(ch)
}

func (f *fakeFS) stops(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped[path]
}

// find is the index of the entry at path, found without regard to case.
func (f *fakeFS) find(path string) (dir string, i int) {
	dir = filepath.Dir(path)
	return dir, slices.IndexFunc(f.dirs[dir], func(e model.Entry) bool { return strings.EqualFold(e.Name, filepath.Base(path)) })
}

func (f *fakeFS) Identify(path string) (model.Identity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	dir, i := f.find(path)
	if i < 0 {
		return model.Identity{}, nil
	}
	h := fnv.New64()
	h.Write([]byte(strings.ToLower(filepath.Join(dir, f.dirs[dir][i].Name))))
	return model.Identity{Exists: true, Kind: f.dirs[dir][i].Kind, Dev: 1, Ino: h.Sum64()}, nil
}

func (f *fakeFS) Commit(from, to string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noExclusive {
		return errors.ErrUnsupported
	}
	// As on APFS, the file itself under another case is not in the way.
	if _, j := f.find(to); j >= 0 && !strings.EqualFold(from, to) {
		return fs.ErrExist
	}
	if f.caseExclusive && strings.EqualFold(from, to) {
		return fs.ErrExist
	}
	return f.renameLocked(from, to)
}

func (f *fakeFS) renameLocked(from, to string) error {
	dir, i := f.find(from)
	if i < 0 {
		return os.ErrNotExist
	}
	f.dirs[dir][i].Name = filepath.Base(to)
	return nil
}

func (f *fakeFS) readsOf(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[path]
}

// manualTicker is a clock the test ticks by hand, one channel for each
// interval.
type manualTicker struct {
	mu  sync.Mutex
	chs map[time.Duration]chan time.Time
	// polled is told when the engine has scheduled a tick's reads.
	polled chan struct{}
}

func (m *manualTicker) ticker(d time.Duration) (<-chan time.Time, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.chs == nil {
		m.chs = map[time.Duration]chan time.Time{}
	}
	ch := make(chan time.Time)
	m.chs[d] = ch
	return ch, func() {}
}

func (m *manualTicker) tick(t *testing.T, d time.Duration) {
	t.Helper()
	m.mu.Lock()
	ch := m.chs[d]
	m.mu.Unlock()
	select {
	case ch <- time.Now():
	case <-time.After(5 * time.Second):
		t.Fatal("the engine does not take the tick")
	}
	<-m.polled
}

func start(t *testing.T, fsys FS) (*Engine, *manualTicker) {
	t.Helper()
	clock := &manualTicker{polled: make(chan struct{})}
	e := New(fsys, Options{Ticker: clock.ticker, polled: func() { clock.polled <- struct{}{} }})
	t.Cleanup(e.Close)
	return e, clock
}

func idle(t *testing.T, e *Engine) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.Idle(ctx); err != nil {
		t.Fatal("the engine does not settle:", err)
	}
}

// drain is every event waiting in the channel. Idle has returned, so every
// event made is in the queue.
func drain(e *Engine) []Event {
	var evs []Event
	for {
		select {
		case ev := <-e.Events():
			evs = append(evs, ev)
		case <-time.After(50 * time.Millisecond):
			return evs
		}
	}
}

func names(ev Event) []string {
	var ns []string
	for _, e := range ev.Listing.Entries {
		ns = append(ns, e.Name)
	}
	return ns
}

func TestOpenSendsTheListing(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "x", "y")
	e, _ := start(t, f)
	gen := e.Open(1, "/a/")
	idle(t, e)
	evs := drain(e)
	if len(evs) != 1 {
		t.Fatalf("%d events, want 1", len(evs))
	}
	ev := evs[0]
	if ev.View != 1 || ev.Gen != gen || ev.Err != nil || ev.Listing.Path != "/a" || ev.Listing.Volume.FSType != "apfs" || !slices.Equal(names(ev), []string{"x", "y"}) {
		t.Errorf("event = %+v", ev)
	}
}

// A directory left before its read ends is never sent: only the latest
// open of a view reaches the screen, and the read left is canceled.
func TestALeftDirectoryIsNeverSent(t *testing.T) {
	f := newFakeFS()
	f.set("/slow", "old")
	f.set("/fast", "new")
	open := f.gate("/slow")
	defer open()
	e, _ := start(t, f)
	e.Open(1, "/slow")
	<-f.started
	gen := e.Open(1, "/fast")
	idle(t, e)
	evs := drain(e)
	if len(evs) != 1 || evs[0].Gen != gen || evs[0].Listing.Path != "/fast" {
		t.Fatalf("events = %+v", evs)
	}
}

// Opening another directory never waits for a read stuck in the system,
// as one on a network volume that does not answer, and the stuck read's
// result is never sent when it ends.
func TestOpenDoesNotWaitForAStuckRead(t *testing.T) {
	f := newFakeFS()
	f.set("/nas", "remote")
	f.network["/nas"] = true
	f.stuck["/nas"] = true
	f.set("/local", "here")
	open := f.gate("/nas")
	e, _ := start(t, f)
	e.Open(1, "/nas")
	<-f.started
	gen := e.Open(1, "/local")
	select {
	case ev := <-e.Events():
		if ev.Gen != gen || ev.Listing.Path != "/local" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new directory waited for the stuck read")
	}
	open()
	idle(t, e)
	if evs := drain(e); len(evs) != 0 {
		t.Fatalf("the stuck read was sent: %+v", evs)
	}
	// The view goes on as usual after it.
	e.Reload(1)
	idle(t, e)
	if evs := drain(e); len(evs) != 1 || evs[0].Listing.Path != "/local" {
		t.Fatalf("events = %+v", evs)
	}
}

// A view forgotten and opened again never takes the read of its first
// open for its own.
func TestForgetThenOpen(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "a")
	f.set("/b", "b")
	open := f.gate("/a")
	e, _ := start(t, f)
	e.Open(1, "/a")
	<-f.started
	e.Forget(1)
	gen := e.Open(1, "/b")
	open()
	idle(t, e)
	evs := drain(e)
	if len(evs) != 1 || evs[0].Gen != gen || evs[0].Listing.Path != "/b" {
		t.Fatalf("events = %+v", evs)
	}
}

// A poll sends a directory only when it changed.
func TestPollSendsOnlyChanges(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "x")
	e, clock := start(t, f)
	e.Open(1, "/a")
	idle(t, e)
	drain(e)

	clock.tick(t, pollLocal)
	idle(t, e)
	if evs := drain(e); len(evs) != 0 || f.readsOf("/a") != 2 {
		t.Fatalf("an unchanged poll sent %+v after %d reads", evs, f.readsOf("/a"))
	}
	f.set("/a", "x", "z")
	clock.tick(t, pollLocal)
	idle(t, e)
	evs := drain(e)
	if len(evs) != 1 || !slices.Equal(names(evs[0]), []string{"x", "z"}) {
		t.Fatalf("a changed poll sent %+v", evs)
	}
	// A network volume is polled on its own clock.
	clock.tick(t, pollNetwork)
	idle(t, e)
	if f.readsOf("/a") != 3 {
		t.Errorf("the network clock read a local directory: %d reads", f.readsOf("/a"))
	}
}

// The screen owns the entries it gets: changing them at once neither races
// with the engine nor changes what the next read is compared with.
func TestTheScreenOwnsTheEntries(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "x", "y")
	e, clock := start(t, f)
	e.Open(1, "/a")
	ev := <-e.Events()
	slices.Reverse(ev.Listing.Entries)
	ev.Listing.Entries[0].Name = "changed"
	idle(t, e)
	clock.tick(t, pollLocal)
	idle(t, e)
	if evs := drain(e); len(evs) != 0 {
		t.Fatalf("an unchanged directory was sent after the screen changed its entries: %+v", evs)
	}
}

// A local directory is watched: a change told is read and sent, and the
// polls leave it alone. Leaving it stops the watch.
func TestWatchedDirectory(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "x")
	f.set("/b", "y")
	f.watchable["/a"] = true
	e, clock := start(t, f)
	e.Open(1, "/a")
	idle(t, e)
	drain(e)
	reads := f.readsOf("/a")

	clock.tick(t, pollLocal)
	idle(t, e)
	if f.readsOf("/a") != reads {
		t.Fatal("a watched directory was polled")
	}
	f.set("/a", "x", "new")
	if !f.notify("/a") {
		t.Fatal("no watch is live")
	}
	waitFor(t, func() bool { return f.readsOf("/a") > reads })
	idle(t, e)
	evs := drain(e)
	if len(evs) != 1 || !slices.Equal(names(evs[0]), []string{"new", "x"}) && !slices.Equal(names(evs[0]), []string{"x", "new"}) {
		t.Fatalf("events after a change = %+v", evs)
	}

	e.Open(1, "/b")
	idle(t, e)
	waitFor(t, func() bool { return f.stops("/a") == 1 })
	if f.notify("/a") {
		t.Error("the watch of a directory left is live")
	}
}

// A watch that ends by itself, as when its directory goes, hands the
// directory to the polls, and a read that succeeds watches it again.
func TestAWatchThatEndsIsPolled(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "x")
	f.watchable["/a"] = true
	e, clock := start(t, f)
	e.Open(1, "/a")
	idle(t, e)
	drain(e)
	reads := f.readsOf("/a")
	f.end(t, "/a")
	waitFor(t, func() bool { return f.readsOf("/a") > reads })
	idle(t, e)
	if !f.notify("/a") {
		t.Fatal("not watched again after a read that succeeded")
	}
	f.mu.Lock()
	f.watchable["/a"] = false
	f.mu.Unlock()
	reads = f.readsOf("/a")
	f.end(t, "/a")
	waitFor(t, func() bool { return f.readsOf("/a") > reads })
	idle(t, e)
	reads = f.readsOf("/a")
	clock.tick(t, pollLocal)
	idle(t, e)
	if f.readsOf("/a") != reads+1 {
		t.Errorf("not polled after the watch ended: %d reads, want %d", f.readsOf("/a"), reads+1)
	}
}

// A directory the system will not watch, and one on a network volume, are
// polled.
func TestUnwatchedDirectoriesArePolled(t *testing.T) {
	f := newFakeFS()
	f.set("/big", "x")
	f.set("/nas", "y")
	f.network["/nas"] = true
	f.watchable["/nas"] = true
	e, clock := start(t, f)
	e.Open(1, "/big")
	e.Open(2, "/nas")
	idle(t, e)
	drain(e)
	if f.notify("/nas") {
		t.Fatal("a network volume was watched")
	}
	big, nas := f.readsOf("/big"), f.readsOf("/nas")
	clock.tick(t, pollLocal)
	clock.tick(t, pollNetwork)
	idle(t, e)
	if f.readsOf("/big") != big+1 || f.readsOf("/nas") != nas+1 {
		t.Errorf("reads: /big %d→%d, /nas %d→%d", big, f.readsOf("/big"), nas, f.readsOf("/nas"))
	}
}

// Rename never replaces another file, renames a file to itself under
// another case, and sends the directory again.
func TestRename(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "x", "y")
	e, _ := start(t, f)
	e.Open(1, "/a")
	idle(t, e)
	drain(e)

	if err := e.Rename("/a", "x", "y"); !errors.Is(err, policy.ErrExists) {
		t.Fatalf("onto y: %v", err)
	}
	if err := e.Rename("/a", "x", "X"); err != nil {
		t.Fatalf("to X: %v", err)
	}
	if err := e.Rename("/a", "X", "z"); err != nil {
		t.Fatalf("to z: %v", err)
	}
	idle(t, e)
	evs := drain(e)
	if len(evs) == 0 || !slices.Equal(names(evs[len(evs)-1]), []string{"z", "y"}) {
		t.Fatalf("events = %+v", evs)
	}
	for _, bad := range []string{"", "..", "a/b"} {
		if err := e.Rename("/a", "z", bad); err == nil {
			t.Errorf("renamed to %q", bad)
		}
	}
	f.mu.Lock()
	f.caseExclusive = true
	f.mu.Unlock()
	if err := e.Rename("/a", "z", "Z"); !errors.Is(err, policy.ErrSpelling) {
		t.Errorf("a change of case refused by the volume: %v", err)
	}
	f.mu.Lock()
	f.noExclusive = true
	f.mu.Unlock()
	if err := e.Rename("/a", "z", "w"); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("without an exclusive rename: %v", err)
	}
}

// On a real disk, a rename onto a hard link of the file is refused and
// both names stay; a change of case alone goes through where the volume
// takes it.
func TestRenameOnDisk(t *testing.T) {
	dir := t.TempDir()
	a, h := filepath.Join(dir, "a"), filepath.Join(dir, "h")
	if err := os.WriteFile(a, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(a, h); err != nil {
		t.Fatal(err)
	}
	e, _ := start(t, bbfs.Disk{})
	if err := e.Rename(dir, "a", "h"); !errors.Is(err, policy.ErrExists) {
		t.Errorf("onto a hard link: %v", err)
	}
	for _, p := range []string{a, h} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	err := e.Rename(dir, "a", "A")
	if err != nil && !errors.Is(err, policy.ErrSpelling) && !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("a change of case: %v", err)
	}
}

// Reload sends the directory even when nothing changed.
func TestReloadAlwaysSends(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "x")
	e, _ := start(t, f)
	gen := e.Open(1, "/a")
	idle(t, e)
	drain(e)
	e.Reload(1)
	idle(t, e)
	if evs := drain(e); len(evs) != 1 || evs[0].Gen != gen {
		t.Fatalf("events = %+v", evs)
	}
}

// A reload asked for while a read runs is not lost: one more read follows.
func TestReloadWhileReading(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "x")
	open := f.gate("/a")
	e, _ := start(t, f)
	e.Open(1, "/a")
	<-f.started
	f.set("/a", "x", "y")
	e.Reload(1)
	open()
	idle(t, e)
	evs := drain(e)
	if len(evs) != 2 || !slices.Equal(names(evs[1]), []string{"x", "y"}) || f.readsOf("/a") != 2 {
		t.Fatalf("events = %+v after %d reads", evs, f.readsOf("/a"))
	}
}

// An error is sent once, with the directory's path, and again only when
// it changes; a poll that reads the directory again after it is fixed
// sends it.
func TestErrors(t *testing.T) {
	f := newFakeFS()
	f.errs["/a"] = os.ErrPermission
	e, clock := start(t, f)
	e.Open(1, "/a")
	idle(t, e)
	evs := drain(e)
	if len(evs) != 1 || !errors.Is(evs[0].Err, os.ErrPermission) || evs[0].Listing.Path != "/a" {
		t.Fatalf("events = %+v", evs)
	}
	clock.tick(t, pollLocal)
	idle(t, e)
	if evs := drain(e); len(evs) != 0 {
		t.Fatalf("the same error sent again: %+v", evs)
	}
	f.set("/a", "x")
	clock.tick(t, pollLocal)
	idle(t, e)
	if evs := drain(e); len(evs) != 1 || evs[0].Err != nil || !slices.Equal(names(evs[0]), []string{"x"}) {
		t.Fatalf("events = %+v", evs)
	}
}

// A directory read while a file operation changes it is read again when
// the operation ends, so that the screen does not keep the half-changed
// state.
func TestHoldReadsAgain(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "x")
	e, clock := start(t, f)
	e.Open(1, "/a")
	idle(t, e)
	drain(e)

	release := e.Hold("/a/")
	f.set("/a", "x", "half")
	clock.tick(t, pollLocal)
	idle(t, e)
	drain(e)
	f.set("/a", "x", "done")
	release()
	release() // a second call does nothing
	idle(t, e)
	evs := drain(e)
	if len(evs) != 1 || !slices.Equal(names(evs[0]), []string{"done", "x"}) && !slices.Equal(names(evs[0]), []string{"x", "done"}) {
		t.Fatalf("events after the hold = %+v", evs)
	}
	// A hold with no read during it reads nothing more.
	reads := f.readsOf("/a")
	e.Hold("/a")()
	idle(t, e)
	if f.readsOf("/a") != reads {
		t.Errorf("a hold with no read during it read again")
	}
}

// A hold covers the views of the directories under the one held too, as a
// tree shows them open: one read during the hold reads again when it ends,
// and a view beside it, whose name only starts the same, is left alone.
func TestHoldReadsAgainUnder(t *testing.T) {
	f := newFakeFS()
	f.set("/a", "b")
	f.set("/a/b", "x")
	f.set("/ab", "y")
	e, clock := start(t, f)
	e.Open(1, "/a")
	e.Open(2, "/a/b")
	e.Open(3, "/ab")
	idle(t, e)
	drain(e)

	release := e.Hold("/a")
	f.set("/a/b", "x", "half")
	f.set("/ab", "y", "z")
	clock.tick(t, pollLocal)
	idle(t, e)
	drain(e)
	f.set("/a/b", "x", "done")
	f.set("/ab", "y", "zz")
	release()
	idle(t, e)
	evs := drain(e)
	if len(evs) != 1 || evs[0].View != 2 || !slices.Contains(names(evs[0]), "done") {
		t.Fatalf("events after the hold = %+v", evs)
	}
}

// A slow network volume never makes a local read wait, and runs at most
// its own number of reads at once.
func TestNetworkReadsDoNotHoldLocalOnes(t *testing.T) {
	f := newFakeFS()
	var opens []func()
	for i := range 5 {
		p := "/net/" + string(rune('a'+i))
		f.set(p, "n")
		f.network[p] = true
		opens = append(opens, f.gate(p))
	}
	f.set("/local", "l")
	e, _ := start(t, f)
	for i := range 5 {
		e.Open(View(10+i), "/net/"+string(rune('a'+i)))
	}
	for range maxNetworkReads {
		<-f.started
	}
	gen := e.Open(1, "/local")
	select {
	case ev := <-e.Events():
		if ev.Gen != gen {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a local read waited for the network ones")
	}
	for _, open := range opens {
		open()
	}
	idle(t, e)
	if f.most[true] != maxNetworkReads {
		t.Errorf("%d network reads at once, want %d", f.most[true], maxNetworkReads)
	}
}

func TestLimiterOrder(t *testing.T) {
	l := newLimiter(1)
	ctx := context.Background()
	if err := l.acquire(ctx, prioPoll); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 3)
	var wg sync.WaitGroup
	wait := func(name string, p priority) {
		wg.Go(func() {
			if err := l.acquire(ctx, p); err == nil {
				got <- name
				l.release()
			}
		})
	}
	wait("poll", prioPoll)
	waitFor(t, func() bool { return queued(l) == 1 })
	wait("user", prioUser)
	waitFor(t, func() bool { return queued(l) == 2 })
	// One that gives up while waiting leaves no trace.
	cctx, cancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() { errc <- l.acquire(cctx, prioUser) }()
	waitFor(t, func() bool { return queued(l) == 3 })
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	l.release()
	wg.Wait()
	close(got)
	if order := slices.Collect(chanSeq(got)); !slices.Equal(order, []string{"user", "poll"}) {
		t.Errorf("order = %v", order)
	}
	if l.free != 1 {
		t.Errorf("%d places free, want 1", l.free)
	}
}

func queued(l *limiter) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, w := range l.wait {
		n += len(w)
	}
	return n
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

func chanSeq[T any](ch <-chan T) iter.Seq[T] {
	return func(yield func(T) bool) {
		for v := range ch {
			if !yield(v) {
				return
			}
		}
	}
}

// The engine reads a real directory, and sees a directory made in it.
func TestRealDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, clock := start(t, bbfs.Disk{})
	e.Open(1, dir)
	idle(t, e)
	evs := drain(e)
	if len(evs) != 1 || evs[0].Err != nil || !slices.Equal(names(evs[0]), []string{"a"}) || evs[0].Listing.Entries[0].Size != 2 {
		t.Fatalf("events = %+v", evs)
	}
	if err := os.Mkdir(filepath.Join(dir, "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	if evs[0].Listing.Volume.Network {
		clock.tick(t, pollNetwork)
	}
	// On a local disk the system tells of the change.
	select {
	case ev := <-e.Events():
		if !slices.Equal(names(ev), []string{"a", "b"}) || ev.Listing.Entries[1].Kind != model.KindDir {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new directory was never sent")
	}
}

// The jobs' writes, which the tests of reads do not use; jobs_test.go
// tests the jobs on a real disk.
func (f *fakeFS) Exchange(a, b string) error        { return errors.ErrUnsupported }
func (f *fakeFS) Mkdir(string) error                { return errors.ErrUnsupported }
func (f *fakeFS) Symlink(string, string) error      { return errors.ErrUnsupported }
func (f *fakeFS) Readlink(string) (string, error)   { return "", errors.ErrUnsupported }
func (f *fakeFS) Remove(string) error               { return errors.ErrUnsupported }
func (f *fakeFS) Rmdir(string) error                { return errors.ErrUnsupported }
func (f *fakeFS) RealPath(p string) (string, error) { return p, nil }
func (f *fakeFS) CopyMeta(string, string) (model.CopyResult, error) {
	return model.CopyResult{}, errors.ErrUnsupported
}
func (f *fakeFS) ReadHead(context.Context, string, int) ([]byte, error) {
	return nil, errors.ErrUnsupported
}
func (f *fakeFS) CommitTemp(from, to string) error { return f.Commit(from, to) }
func (f *fakeFS) RemoveTree(context.Context, string, func(string, int64)) error {
	return errors.ErrUnsupported
}
func (f *fakeFS) XattrsKept(string, string) (bool, error) { return true, nil }
func (f *fakeFS) CopyFile(context.Context, string, string, func(int64)) (model.CopyResult, error) {
	return model.CopyResult{}, errors.ErrUnsupported
}

// Reads stuck on a network mount that does not answer hold only that
// mount's places: another mount's reads go on.
func TestStuckMountHoldsOnlyItself(t *testing.T) {
	f := newFakeFS()
	var opens []func()
	for i := range maxNetworkReads {
		p := "/slow/" + string(rune('a'+i))
		f.set(p, "n")
		f.network[p] = true
		f.stuck[p] = true
		opens = append(opens, f.gate(p))
	}
	f.set("/fast/x", "n")
	f.network["/fast/x"] = true
	e, _ := start(t, f)
	for i := range maxNetworkReads {
		e.Open(View(10+i), "/slow/"+string(rune('a'+i)))
	}
	for range maxNetworkReads {
		<-f.started
	}
	gen := e.Open(1, "/fast/x")
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-e.Events():
			if ev.View == 1 && ev.Gen == gen {
				for _, open := range opens {
					open()
				}
				idle(t, e)
				return
			}
		case <-timeout:
			t.Fatal("a read of another mount waited for the stuck one")
		}
	}
}

// namesFS is a fakeFS that reads the names of a directory first.
type namesFS struct{ *fakeFS }

func (n namesFS) ReadNames(_ context.Context, path string) ([]model.Entry, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var es []model.Entry
	for _, e := range n.dirs[path] {
		es = append(es, model.Entry{Name: e.Name, Kind: e.Kind})
	}
	return es, nil
}

// On a network volume, an FS that reads names first sends them before
// the whole listing; a local one, and a poll, send only the listing.
func TestNamesFirst(t *testing.T) {
	f := newFakeFS()
	f.set("/net/d", "a", "b")
	f.network["/net/d"] = true
	f.set("/local", "x")
	open := f.gate("/net/d")
	e, clock := start(t, namesFS{f})
	gen := e.Open(1, "/net/d")
	ev := next(t, e)
	if !ev.Listing.Partial || ev.Gen != gen || len(ev.Listing.Entries) != 2 || !ev.Listing.Volume.Network {
		t.Fatalf("first: %+v", ev)
	}
	open()
	if ev := next(t, e); ev.Listing.Partial || len(ev.Listing.Entries) != 2 {
		t.Fatalf("then: %+v", ev)
	}
	// Read again, the directory keeps what it showed until the listing.
	e.Reload(1)
	if ev := next(t, e); ev.Listing.Partial {
		t.Errorf("reload sent names: %+v", ev)
	}
	e.Open(2, "/local")
	if ev := next(t, e); ev.Listing.Partial {
		t.Errorf("local: %+v", ev)
	}
	f.set("/net/d", "a", "b", "c")
	clock.tick(t, pollNetwork)
	idle(t, e)
	for {
		select {
		case ev := <-e.Events():
			if ev.Listing.Partial {
				t.Errorf("a poll sent names: %+v", ev)
			}
			continue
		default:
		}
		break
	}
}

// next is e's next event.
func next(t *testing.T, e *Engine) Event {
	t.Helper()
	select {
	case ev := <-e.Events():
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return Event{}
}
