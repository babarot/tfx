package tui

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/model"
)

// fakeQuickLook stands in for the Quick Look panel: each window it opens
// stays until it is stopped or closed from its own side, as the user would.
type fakeQuickLook struct {
	mu     sync.Mutex
	events []string
	opened chan []string
	// closing makes the window of the paths it holds end by itself.
	closing map[string]chan struct{}
}

func newFakeQuickLook() *fakeQuickLook {
	return &fakeQuickLook{opened: make(chan []string, 10), closing: map[string]chan struct{}{}}
}

func (f *fakeQuickLook) run(ctx context.Context, paths []string) error {
	key := strings.Join(paths, " ")
	f.mu.Lock()
	f.events = append(f.events, "start "+key)
	own := make(chan struct{})
	f.closing[key] = own
	f.mu.Unlock()
	f.opened <- paths
	defer func() {
		f.mu.Lock()
		f.events = append(f.events, "end "+key)
		f.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-own:
		return nil
	}
}

// userCloses ends the window of paths from its own side.
func (f *fakeQuickLook) userCloses(paths ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.closing[strings.Join(paths, " ")])
}

func (f *fakeQuickLook) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.events)
}

// launch runs cmd as the screen would, apart from m, and returns what it
// sends.
func launch(cmd tea.Cmd) <-chan tea.Msg {
	out := make(chan tea.Msg, 1)
	go func() { out <- cmd() }()
	return out
}

func waitFor[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out: %s", what)
		panic("unreachable")
	}
}

func withQuickLook(f *fakeQuickLook) startOpt {
	return func(s *Settings) { s.QuickLook = f.run }
}

const homeDir = "/home/me/src/tfx/"

// p opens the file under the cursor, or the files marked, in Quick Look;
// it is not counted as running, and does not stop quitting.
func TestQuickLookOpens(t *testing.T) {
	ql := newFakeQuickLook()
	m, _ := loaded(t, withQuickLook(ql))
	onto(t, m, "README.md")
	cmd := m.key(keyOf("p"))
	if cmd == nil {
		t.Fatal("nothing started")
	}
	done := launch(cmd)
	if got := waitFor(t, ql.opened, "the window"); !slices.Equal(got, []string{homeDir + "README.md"}) {
		t.Errorf("opened %v", got)
	}
	if m.commands != 0 || m.ql == nil {
		t.Errorf("running %d, window %v", m.commands, m.ql)
	}
	if !quits(m.key(keyOf("q"))) {
		t.Error("quitting asked about a Quick Look window")
	}
	waitFor(t, done, "the window stopped by quitting")

	// Marked files open together, in one window.
	m, _ = loaded(t, withQuickLook(ql))
	onto(t, m, "README.md")
	press(m, "space")
	onto(t, m, "build.sh")
	press(m, "space")
	done = launch(m.key(keyOf("p")))
	if got := waitFor(t, ql.opened, "the window"); !slices.Equal(got, []string{homeDir + "build.sh", homeDir + "README.md"}) {
		t.Errorf("marked: opened %v", got)
	}
	if len(m.panes[0].tab().marks) != 2 {
		t.Error("the marks were dropped")
	}
	m.bye()
	waitFor(t, done, "the window stopped")
}

// p again for the same files closes the window; p for others stops the
// window before opening the new one, so there are never two.
func TestQuickLookToggleAndReplace(t *testing.T) {
	ql := newFakeQuickLook()
	m, _ := loaded(t, withQuickLook(ql))
	onto(t, m, "README.md")
	first := launch(m.key(keyOf("p")))
	waitFor(t, ql.opened, "the first window")

	onto(t, m, "build.sh")
	second := launch(m.key(keyOf("p")))
	waitFor(t, ql.opened, "the second window")
	want := []string{"start " + homeDir + "README.md", "end " + homeDir + "README.md", "start " + homeDir + "build.sh"}
	if got := ql.log(); !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
	// The end of the window that was replaced is not the one open.
	m.Update(waitFor(t, first, "the first end"))
	if m.ql == nil || !slices.Equal(m.ql.paths, []string{homeDir + "build.sh"}) {
		t.Errorf("the window open after the first one ended: %v", m.ql)
	}

	if cmd := m.key(keyOf("p")); cmd != nil {
		t.Error("closing started something")
	}
	if m.ql != nil {
		t.Error("p for the same file left the window open")
	}
	msg := waitFor(t, second, "the second end")
	m.Update(msg)
	if strings.Contains(screen(m), "context canceled") {
		t.Errorf("a stop was said as a failure:\n%s", screen(m))
	}
}

// A window closed from its own side ends by itself: the screen forgets
// it, and p opens a new one.
func TestQuickLookEndsByItself(t *testing.T) {
	ql := newFakeQuickLook()
	m, _ := loaded(t, withQuickLook(ql))
	onto(t, m, "README.md")
	done := launch(m.key(keyOf("p")))
	waitFor(t, ql.opened, "the window")
	ql.userCloses(homeDir + "README.md")
	m.Update(waitFor(t, done, "the end"))
	if m.ql != nil {
		t.Error("the window is still thought open")
	}
	if strings.Contains(screen(m), "Quick Look:") && strings.Contains(strings.ToLower(screen(m)), "failed") {
		t.Errorf("a close was said as a failure:\n%s", screen(m))
	}
	done = launch(m.key(keyOf("p")))
	waitFor(t, ql.opened, "the window again")
	m.bye()
	waitFor(t, done, "the stop")
}

// A window that fails is said on the status line.
func TestQuickLookFails(t *testing.T) {
	m, _ := loaded(t, func(s *Settings) {
		s.QuickLook = func(context.Context, []string) error { return context.DeadlineExceeded }
	})
	onto(t, m, "README.md")
	press(m, "p")
	if !strings.Contains(screen(m), "Quick Look: ") || !strings.Contains(screen(m), "deadline") {
		t.Errorf("the failure:\n%s", screen(m))
	}
	if m.ql != nil {
		t.Error("a failed window is still thought open")
	}
}

// Where there is no Quick Look, in a zip, and on a row that is no file,
// p refuses and starts nothing.
func TestQuickLookRefuses(t *testing.T) {
	ql := newFakeQuickLook()

	m, _ := loaded(t)
	onto(t, m, "README.md")
	if cmd := m.key(keyOf("p")); cmd != nil || !strings.Contains(screen(m), "Quick Look is macOS only") {
		t.Errorf("without Quick Look: cmd %v:\n%s", cmd, screen(m))
	}

	m, f := withZip(t)
	m.set.QuickLook = ql.run
	inZip(t, m, f)
	onto(t, m, "top.txt")
	if cmd := m.key(keyOf("p")); cmd != nil || !strings.Contains(screen(m), "not on the disk") {
		t.Errorf("in a zip: cmd %v:\n%s", cmd, screen(m))
	}

	m, _ = loaded(t, withQuickLook(ql))
	press(m, "g")
	if p := m.panes[0].tab(); p.cursor != -1 {
		t.Fatalf("the cursor is on row %d", p.cursor)
	}
	if cmd := m.key(keyOf("p")); cmd != nil || m.ql != nil {
		t.Errorf("on the parent row: cmd %v, window %v", cmd, m.ql)
	}

	// While the directory is read.
	m, _ = loaded(t, withQuickLook(ql))
	press(m, "j", "enter")
	if cmd := m.key(keyOf("p")); cmd != nil || m.ql != nil {
		t.Errorf("while reading: cmd %v, window %v", cmd, m.ql)
	}

	// On a row gone from the disk.
	m, f = loaded(t, withQuickLook(ql))
	onto(t, m, "README.md")
	press(m, "j")
	onto(t, m, "README.md")
	gone := slices.DeleteFunc(fixture(), func(e model.Entry) bool { return e.Name == "README.md" })
	result(m, f, leftView, gone...)
	if r, ok := m.panes[0].tab().current(); !ok || !r.gone {
		t.Fatalf("the row is not gone: %v %v", r, ok)
	}
	if cmd := m.key(keyOf("p")); cmd != nil || !strings.Contains(screen(m), "is gone") {
		t.Errorf("on a gone row: cmd %v:\n%s", cmd, screen(m))
	}
	if got := ql.log(); len(got) != 0 {
		t.Errorf("started anyway: %v", got)
	}
}

// In a tree, the path is the full path of a file in an open directory.
func TestQuickLookInTree(t *testing.T) {
	ql := newFakeQuickLook()
	m, f := treeOf(t, withQuickLook(ql))
	unfoldDocs(t, m, f)
	onto(t, m, "a.txt")
	done := launch(m.key(keyOf("p")))
	if got := waitFor(t, ql.opened, "the window"); !slices.Equal(got, []string{home + "/docs/a.txt"}) {
		t.Errorf("opened %v", got)
	}
	m.bye()
	waitFor(t, done, "the stop")
}

// A window opened right after one was closed waits for the closed one to
// end, so there are never two.
func TestQuickLookReopenWaits(t *testing.T) {
	ql := newFakeQuickLook()
	hold := make(chan struct{})
	m, _ := loaded(t, func(s *Settings) {
		s.QuickLook = func(ctx context.Context, paths []string) error {
			err := ql.run(ctx, paths)
			if len(ql.log()) == 2 {
				<-hold // the first one is slow to end
			}
			return err
		}
	})
	onto(t, m, "README.md")
	first := launch(m.key(keyOf("p")))
	waitFor(t, ql.opened, "the first window")
	if cmd := m.key(keyOf("p")); cmd != nil { // closes it
		t.Fatal("closing started something")
	}
	second := launch(m.key(keyOf("p"))) // opens it again at once
	select {
	case <-ql.opened:
		t.Fatal("opened before the one closed had ended")
	case <-time.After(200 * time.Millisecond):
	}
	close(hold)
	waitFor(t, ql.opened, "the second window")
	waitFor(t, first, "the first end")
	m.closeQuickLook(5 * time.Second)
	waitFor(t, second, "the second end")
	want := []string{"start " + homeDir + "README.md", "end " + homeDir + "README.md", "start " + homeDir + "README.md", "end " + homeDir + "README.md"}
	if got := ql.log(); !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
}

// Closing at the end of the screen stops the window and waits for it; a
// window that does not end is not waited for past the limit.
func TestQuickLookClosesAtTheEnd(t *testing.T) {
	ql := newFakeQuickLook()
	m, _ := loaded(t, withQuickLook(ql))
	onto(t, m, "README.md")
	done := launch(m.key(keyOf("p")))
	waitFor(t, ql.opened, "the window")
	m.closeQuickLook(5 * time.Second)
	if got := ql.log(); len(got) != 2 || got[1] != "end "+homeDir+"README.md" {
		t.Errorf("not ended when closeQuickLook returned: %v", got)
	}
	waitFor(t, done, "the end")

	m, _ = loaded(t, func(s *Settings) {
		s.QuickLook = func(context.Context, []string) error { select {} }
	})
	onto(t, m, "README.md")
	launch(m.key(keyOf("p")))
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	m.closeQuickLook(100 * time.Millisecond)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("waited %v", d)
	}
}
