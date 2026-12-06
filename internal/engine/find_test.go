package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeFinder is a finder the test drives: each find takes the batches
// sent on its channel, and ends when it is closed or the find is stopped.
type fakeFinder struct {
	mu    sync.Mutex
	runs  []*fakeFind
	start chan *fakeFind
}

type fakeFind struct {
	dir     string
	hidden  bool
	batches chan []string
	err     error
	// stopped is closed when the find saw its context end.
	stopped chan struct{}
}

func newFakeFinder() *fakeFinder { return &fakeFinder{start: make(chan *fakeFind, 8)} }

func (f *fakeFinder) find(ctx context.Context, dir string, hidden bool, found func([]string)) error {
	r := &fakeFind{dir: dir, hidden: hidden, batches: make(chan []string), stopped: make(chan struct{})}
	f.mu.Lock()
	f.runs = append(f.runs, r)
	f.mu.Unlock()
	f.start <- r
	for {
		select {
		case <-ctx.Done():
			close(r.stopped)
			return ctx.Err()
		case b, ok := <-r.batches:
			if !ok {
				return r.err
			}
			found(b)
		}
	}
}

// next is the find started next.
func (f *fakeFinder) next(t *testing.T) *fakeFind {
	t.Helper()
	select {
	case r := <-f.start:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no find started")
		return nil
	}
}

func startFinder(t *testing.T) (*Engine, *manualTicker, *fakeFinder) {
	t.Helper()
	clock := &manualTicker{polled: make(chan struct{})}
	ff := newFakeFinder()
	e := New(newFakeFS(), Options{Ticker: clock.ticker, polled: func() { clock.polled <- struct{}{} }, Find: ff.find})
	t.Cleanup(e.Close)
	return e, clock, ff
}

// flush ticks the finder's clock, which sends what waits.
func (m *manualTicker) flush(t *testing.T) {
	t.Helper()
	waitFor(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.chs[findFlush] != nil
	})
	m.mu.Lock()
	ch := m.chs[findFlush]
	m.mu.Unlock()
	select {
	case ch <- time.Now():
	case <-time.After(5 * time.Second):
		t.Fatal("the finder does not take the tick")
	}
}

// findings are the finder's events in the channel, waiting a moment for
// them.
func findings(e *Engine, wait time.Duration) []Finding {
	var out []Finding
	for {
		select {
		case ev := <-e.Events():
			if ev.Find != nil {
				out = append(out, *ev.Find)
			}
		case <-time.After(wait):
			return out
		}
	}
}

// What the finder lists comes in batches as it comes, relative to the
// directory, directories by their slash, before the find ends.
func TestFindStreams(t *testing.T) {
	e, clock, ff := startFinder(t)
	gen := e.Find("/home/me/src/", true)
	r := ff.next(t)
	if r.dir != "/home/me/src" || !r.hidden {
		t.Errorf("find of %q, hidden %v", r.dir, r.hidden)
	}
	r.batches <- []string{"/home/me/src/a/", "/home/me/src/a/b.txt"}
	r.batches <- nil // taken once the batch before is
	clock.flush(t)
	evs := findings(e, 100*time.Millisecond)
	if len(evs) != 1 || evs[0].Gen != gen || evs[0].Done {
		t.Fatalf("first batch: %+v", evs)
	}
	if want := []Found{{"a", true}, {"a/b.txt", false}}; !slices.Equal(evs[0].Found, want) {
		t.Errorf("found %+v", evs[0].Found)
	}
	r.batches <- []string{"/home/me/src/c", "/elsewhere/x", "/home/me/src/"}
	close(r.batches)
	idle(t, e)
	evs = findings(e, 50*time.Millisecond)
	var got []Found
	for _, ev := range evs {
		got = append(got, ev.Found...)
	}
	if len(evs) == 0 || !evs[len(evs)-1].Done || evs[len(evs)-1].Err != nil {
		t.Fatalf("end: %+v", evs)
	}
	if want := []Found{{"c", false}}; !slices.Equal(got, want) {
		t.Errorf("found %+v", got)
	}
}

// A find started again, or stopped, stops the one running, and nothing of
// it is sent after.
func TestFindGenerations(t *testing.T) {
	e, _, ff := startFinder(t)
	old := e.Find("/a", false)
	r1 := ff.next(t)
	gen := e.Find("/b", false)
	select {
	case <-r1.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the first find was not stopped")
	}
	r2 := ff.next(t)
	r2.batches <- []string{"/b/x"}
	close(r2.batches)
	idle(t, e)
	for _, ev := range findings(e, 50*time.Millisecond) {
		if ev.Gen == old {
			t.Errorf("an event of the stopped find: %+v", ev)
		}
		if ev.Gen != gen {
			t.Errorf("an event of another find: %+v", ev)
		}
	}

	gen = e.Find("/c", false)
	r3 := ff.next(t)
	e.StopFind(gen - 1) // not this find's: nothing stops
	select {
	case <-r3.stopped:
		t.Fatal("stopped by another generation")
	case <-time.After(50 * time.Millisecond):
	}
	e.StopFind(gen)
	select {
	case <-r3.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("StopFind did not stop it")
	}
	idle(t, e)
	if evs := findings(e, 50*time.Millisecond); len(evs) != 0 {
		t.Errorf("events after StopFind: %+v", evs)
	}
}

// A find stops at MaxFound entries and says so; a failure is told; with
// no finder, a find ends at once.
func TestFindEnds(t *testing.T) {
	e, _, ff := startFinder(t)
	e.Find("/a", false)
	r := ff.next(t)
	var many []string
	for i := range MaxFound + 10 {
		many = append(many, fmt.Sprintf("/a/f%d", i))
	}
	go func() { r.batches <- many }()
	select {
	case <-r.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("not stopped at the cap")
	}
	idle(t, e)
	n := 0
	evs := findings(e, 50*time.Millisecond)
	for _, ev := range evs {
		n += len(ev.Found)
	}
	if last := evs[len(evs)-1]; n != MaxFound || !last.Done || !last.Capped || last.Err != nil {
		t.Errorf("%d found, last %+v", n, last)
	}

	e.Find("/b", false)
	r = ff.next(t)
	r.err = errors.New("fd: exit status 1")
	close(r.batches)
	idle(t, e)
	evs = findings(e, 50*time.Millisecond)
	if len(evs) != 1 || !evs[0].Done || evs[0].Err == nil {
		t.Errorf("failure: %+v", evs)
	}

	none := New(newFakeFS(), Options{})
	t.Cleanup(none.Close)
	gen := none.Find("/a", false)
	evs = findings(none, 100*time.Millisecond)
	if len(evs) != 1 || evs[0].Gen != gen || !evs[0].Done || !errors.Is(evs[0].Err, ErrNoFinder) {
		t.Errorf("no finder: %+v", evs)
	}
}

func TestParseFound(t *testing.T) {
	for _, tt := range []struct {
		dir, item string
		want      Found
		ok        bool
	}{
		{"/a", "/a/b/", Found{"b", true}, true},
		{"/a", "/a/b/c.txt", Found{"b/c.txt", false}, true},
		{"/a", "/a/b", Found{"b", false}, true},
		{"/", "/usr/", Found{"usr", true}, true},
		{"/a", "./b", Found{"b", false}, true},
		{"/a", "/ab/c", Found{}, false},
		{"/a", "/a/", Found{}, false},
		{"/a", "", Found{}, false},
	} {
		got, ok := parseFound(tt.dir, tt.item)
		if got != tt.want || ok != tt.ok {
			t.Errorf("%q in %q: %+v %v", tt.item, tt.dir, got, ok)
		}
	}
}
