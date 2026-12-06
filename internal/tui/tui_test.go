package tui

import (
	"context"
	"flag"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/theme"
	"github.com/babarot/tfx/internal/tui/keymap"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// clock is the fixed time of the tests.
var clock = time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC)

// fakeEngine answers nothing by itself: a test sends the results with
// result.
type fakeEngine struct {
	gen     uint64
	opened  map[engine.View][]string
	gens    map[engine.View]uint64
	reloads int
	// forgotten are the views forgotten, in order.
	forgotten []engine.View
	// renames are the renames asked for: dir, from, to.
	renames   [][3]string
	renameErr error
	// started are the jobs started, stopped and answers what was done to
	// them, retried the jobs tried again.
	started []engine.JobSpec
	stopped []uint64
	answers map[uint64]engine.Answer
	retried []uint64
	// files are the contents Peek reads, by path.
	files map[string][]byte
	// lists are the entries List reads, by path.
	lists map[string][]model.Entry
	// mounts are what Mounts reads, mountsErr why it fails.
	mounts    []model.Volume
	mountsErr error
	// finds are the finds started, findStops the finds stopped.
	finds     []fakeFind
	findStops []uint64
}

// fakeFind is a find asked for: its directory, whether the hidden files
// are listed, and its generation.
type fakeFind struct {
	dir    string
	hidden bool
	gen    uint64
}

func (f *fakeEngine) Find(dir string, hidden bool) uint64 {
	f.gen++
	f.finds = append(f.finds, fakeFind{dir, hidden, f.gen})
	return f.gen
}

func (f *fakeEngine) StopFind(gen uint64) { f.findStops = append(f.findStops, gen) }

func (f *fakeEngine) Mounts() ([]model.Volume, error) { return f.mounts, f.mountsErr }

func (f *fakeEngine) Start(spec engine.JobSpec) uint64 {
	f.started = append(f.started, spec)
	return uint64(len(f.started))
}

func (f *fakeEngine) Peek(_ context.Context, path string, n int) ([]byte, error) {
	b, ok := f.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return b[:min(n, len(b))], nil
}

func (f *fakeEngine) List(_ context.Context, path string) ([]model.Entry, error) {
	es, ok := f.lists[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return es, nil
}

func (f *fakeEngine) Stop(id uint64) { f.stopped = append(f.stopped, id) }

func (f *fakeEngine) Answer(id uint64, a engine.Answer) {
	if f.answers == nil {
		f.answers = map[uint64]engine.Answer{}
	}
	f.answers[id] = a
}

func (f *fakeEngine) Retry(id uint64) uint64 {
	f.retried = append(f.retried, id)
	f.started = append(f.started, engine.JobSpec{})
	return uint64(len(f.started))
}

func newFakeEngine() *fakeEngine {
	return &fakeEngine{opened: map[engine.View][]string{}, gens: map[engine.View]uint64{}}
}

func (f *fakeEngine) Open(v engine.View, path string) uint64 {
	f.gen++
	f.opened[v] = append(f.opened[v], path)
	f.gens[v] = f.gen
	return f.gen
}

func (f *fakeEngine) Reload(engine.View) { f.reloads++ }

// Forget records the views forgotten.
func (f *fakeEngine) Forget(v engine.View) { f.forgotten = append(f.forgotten, v) }

// Rename renames in the fake's own record, and fails with renameErr when
// it is set.
func (f *fakeEngine) Rename(dir, from, to string) error {
	f.renames = append(f.renames, [3]string{dir, from, to})
	return f.renameErr
}
func (f *fakeEngine) Events() <-chan engine.Event { return nil }

// last is the path last opened in v.
func (f *fakeEngine) last(v engine.View) string {
	ps := f.opened[v]
	if len(ps) == 0 {
		return ""
	}
	return ps[len(ps)-1]
}

// result sends m the entries of v's latest open.
func result(m *Model, f *fakeEngine, v engine.View, es ...model.Entry) {
	m.Update(eventMsg{View: v, Gen: f.gens[v], Listing: model.Listing{Path: f.last(v), Volume: model.Volume{FSType: "apfs", MountPoint: "/"}, Entries: es}})
}

// failure sends m an error for v's latest open.
func failure(m *Model, f *fakeEngine, v engine.View, err error) {
	m.Update(eventMsg{View: v, Gen: f.gens[v], Err: err})
}

func dir(n string) model.Entry {
	return model.Entry{Name: n, Kind: model.KindDir, Perm: 0o755, ModTime: clock.Add(-time.Hour)}
}

func file(n string, size int64) model.Entry {
	return model.Entry{Name: n, Kind: model.KindFile, Size: size, Perm: 0o644, ModTime: clock.Add(-26 * time.Hour)}
}

// fixture is a directory with an entry of every kind the screen colors.
func fixture() []model.Entry {
	es := []model.Entry{
		dir("docs"), dir("src"),
		{Name: "bin", Kind: model.KindSymlink, Perm: 0o777, ModTime: clock.Add(-48 * time.Hour)},
		{Name: "build.sh", Kind: model.KindFile, Size: 812, Perm: 0o755, ModTime: clock.Add(-2 * time.Hour)},
		file("photo.heic", 2_400_000), file("release.tar.gz", 31_000_000),
		file("README.md", 4_100), file("がぎ.txt", 12),
		file("red\x1b[31m.txt", 5),
	}
	for i := range es {
		es[i].Inode = uint64(100 + i)
	}
	return es
}

type startOpt func(*Settings)

func start(t *testing.T, km keymap.Map, w, h int, opts ...startOpt) (*Model, *fakeEngine) {
	t.Helper()
	f := newFakeEngine()
	set := Settings{
		ThemeDark: theme.DefaultDark, ThemeLight: theme.DefaultLight,
		Dir: "/home/me/src/tfx", Home: "/home/me", Location: time.UTC,
		Now:        func() time.Time { return clock },
		TabNumbers: true, NewTabDir: NewTabCurrent,
		Sort: DefaultSort, LogRows: 4,
	}
	for _, o := range opts {
		o(&set)
	}
	m := New(f, km, logging.Discard(), set)
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m, f
}

// loaded is a screen whose two panes show the fixture.
func loaded(t *testing.T, opts ...startOpt) (*Model, *fakeEngine) {
	t.Helper()
	m, f := start(t, keymap.Default(), 100, 24, opts...)
	result(m, f, leftView, fixture()...)
	result(m, f, rightView, fixture()...)
	return m, f
}

// keyOf is the key message of k, written as tea writes keys.
func keyOf(k string) tea.KeyPressMsg {
	named := map[string]rune{
		"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "backspace": tea.KeyBackspace,
		"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
		"home": tea.KeyHome, "end": tea.KeyEnd, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "delete": tea.KeyDelete,
	}
	if c, ok := named[k]; ok {
		return tea.KeyPressMsg{Code: c}
	}
	if k == "space" {
		return tea.KeyPressMsg{Code: ' ', Text: " "}
	}
	if rest, ok := strings.CutPrefix(k, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: []rune(rest)[0], Mod: tea.ModCtrl}
	}
	r := []rune(k)
	return tea.KeyPressMsg{Code: r[0], Text: k}
}

// press gives m each key, as Update does, and runs what they start
// that ends at once, such as a rename's.
func press(m *Model, keys ...string) {
	for _, k := range keys {
		if keyOf(k).String() != k {
			panic("keyOf(" + k + ") is " + keyOf(k).String())
		}
		run(m, m.key(keyOf(k)))
	}
}

// run runs cmd and gives m what it returns, unless that is quitting or a
// tick, which a test does not wait for.
func run(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.QuitMsg, tickMsg, nil:
	case tea.BatchMsg:
		for _, c := range msg {
			run(m, c)
		}
	case peekedMsg, encodedMsg:
		// What the preview starts next is run too: nothing else.
		_, next := m.Update(msg)
		run(m, next)
	default:
		m.Update(msg)
	}
}

// quits reports whether cmd is tea.Quit.
func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

// cursorName is the name on the disk under the cursor of pane i.
func cursorName(m *Model, i int) string {
	r, _ := m.panes[i].tab().current()
	return r.Name
}

func plainLines(m *Model) []string {
	return strings.Split(ansi.Strip(m.render()), "\n")
}

func TestQuit(t *testing.T) {
	m, _ := start(t, keymap.Default(), 60, 10)
	if !quits(m.key(keyOf("q"))) || !quits(m.key(keyOf(keymap.Interrupt))) {
		t.Error("q and ctrl+c do not quit")
	}
	if quits(m.key(keyOf("x"))) {
		t.Error("x quits")
	}
	km, ps := keymap.Apply(keymap.Default(), map[string][]string{"quit": {"Q"}})
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	m, _ = start(t, km, 60, 10)
	if quits(m.key(keyOf("q"))) || !quits(m.key(keyOf("Q"))) {
		t.Error("quit does not follow its key")
	}
}

// Both panes open the start directory.
func TestStart(t *testing.T) {
	_, f := start(t, keymap.Default(), 60, 10)
	if f.last(leftView) != "/home/me/src/tfx" || f.last(rightView) != "/home/me/src/tfx" {
		t.Errorf("opened %v", f.opened)
	}
}

// Every line is as wide as the terminal at any size, and there are as many
// as it is high.
func TestEveryLineFillsTheWidth(t *testing.T) {
	for _, size := range [][2]int{{100, 24}, {60, 10}, {40, 30}, {20, 5}, {9, 3}, {1, 1}, {200, 60}} {
		m, f := start(t, keymap.Default(), size[0], size[1])
		result(m, f, leftView, fixture()...)
		lines := strings.Split(m.render(), "\n")
		if len(lines) != size[1] {
			t.Errorf("%v: %d lines", size, len(lines))
		}
		for i, l := range lines {
			if w := lipgloss.Width(l); w != size[0] {
				t.Errorf("%v: line %d is %d cells wide: %q", size, i, w, ansi.Strip(l))
			}
		}
	}
	m := New(newFakeEngine(), keymap.Default(), logging.Discard(), Settings{})
	if m.render() != "" {
		t.Error("drawn before the terminal's size is known")
	}
}

// A line cut where a wide character stands is still as wide as the
// terminal: in the header, and in the log area.
func TestCutAtAWideCharacter(t *testing.T) {
	recs := logging.NewRecords(10, func() time.Time { return clock })
	slog.New(recs.Handler(slog.LevelDebug)).Info("enter", logging.KeyDir, "/home/me/日本語/日本語/日本語/日本語/日本語")
	for w := 10; w <= 70; w++ {
		m, f := start(t, keymap.Default(), w, 24, func(s *Settings) { s.Records = recs; s.Dir = "/home/me/日本語の長いディレクトリ名" })
		result(m, f, leftView, file("日本語のとても長いファイルの名前.txt", 1))
		for i, l := range strings.Split(m.render(), "\n") {
			if got := lipgloss.Width(l); got != w {
				t.Errorf("width %d: line %d is %d cells: %q", w, i, got, ansi.Strip(l))
			}
		}
	}
}

// The cursor moves by the nav keys, and tab moves to the other pane.
func TestMove(t *testing.T) {
	m, _ := loaded(t)
	press(m, "j", "j")
	if got := cursorName(m, 0); got != "bin" {
		t.Errorf("after j j: %q", got)
	}
	// The cursor is on the name as the disk has it, decomposed here.
	press(m, "G")
	if got := cursorName(m, 0); got != "\u304b\u3099\u304d\u3099.txt" {
		t.Errorf("after G: %q", got)
	}
	press(m, "j")
	if got := cursorName(m, 0); got != "\u304b\u3099\u304d\u3099.txt" {
		t.Errorf("past the end: %q", got)
	}
	// g goes to the parent row, which is no entry; past it, nothing.
	press(m, "g", "k")
	if _, ok := m.panes[0].tab().current(); ok || m.panes[0].tab().cursor != -1 {
		t.Errorf("past the top: row %d", m.panes[0].tab().cursor)
	}
	press(m, "j")
	if got := cursorName(m, 0); got != "docs" {
		t.Errorf("down from the parent row: %q", got)
	}
	press(m, "ctrl+d")
	if m.panes[0].tab().cursor == 0 {
		t.Error("a page down did not move")
	}
	press(m, "tab", "j")
	if m.active != 1 || cursorName(m, 1) != "src" {
		t.Errorf("after tab j: pane %d on %q", m.active, cursorName(m, 1))
	}
}

// enter opens the directory under the cursor; backspace goes up with the
// cursor on the directory left.
func TestEnterAndLeave(t *testing.T) {
	m, f := loaded(t)
	press(m, "j", "enter")
	if f.last(leftView) != "/home/me/src/tfx/src" {
		t.Fatalf("opened %q", f.last(leftView))
	}
	if got := plainLines(m)[4]; !strings.Contains(got, "reading…") {
		t.Errorf("while reading: %q", got)
	}
	result(m, f, leftView, file("main.go", 100))
	if got := cursorName(m, 0); got != "main.go" {
		t.Errorf("in src: %q", got)
	}
	press(m, "backspace")
	if f.last(leftView) != "/home/me/src/tfx" {
		t.Fatalf("opened %q", f.last(leftView))
	}
	result(m, f, leftView, fixture()...)
	if got := cursorName(m, 0); got != "src" {
		t.Errorf("back up, the cursor is on %q", got)
	}
	if f.last(rightView) != "/home/me/src/tfx" || len(f.opened[rightView]) != 1 {
		t.Errorf("the other pane opened %v", f.opened[rightView])
	}
}

// A file is not entered but opened in the viewer; a symbolic link is
// tried, and a directory that cannot be read is left for the one the pane
// came from, saying why.
func TestEnterFails(t *testing.T) {
	m, f := loaded(t)
	press(m, "G", "enter")
	if len(f.opened[leftView]) != 1 || m.view == nil {
		t.Fatalf("a file was entered: %v", f.opened[leftView])
	}
	press(m, "esc", "g", "j", "j", "j", "enter")
	if f.last(leftView) != "/home/me/src/tfx/bin" {
		t.Fatalf("the link was not tried: %q", f.last(leftView))
	}
	failure(m, f, leftView, &fs.PathError{Op: "open", Path: "/home/me/src/tfx/bin", Err: syscall.ENOTDIR})
	if f.last(leftView) != "/home/me/src/tfx" {
		t.Fatalf("did not go back: %q", f.last(leftView))
	}
	result(m, f, leftView, fixture()...)
	if got := cursorName(m, 0); got != "bin" {
		t.Errorf("back, the cursor is on %q", got)
	}
	lines := plainLines(m)
	if st := lines[len(lines)-1]; !strings.Contains(st, "bin: cannot read: not a directory") {
		t.Errorf("status line: %q", st)
	}
}

// A directory that fails to read where there is nowhere to go back to says
// why in the pane.
func TestUnreadableStart(t *testing.T) {
	m, f := start(t, keymap.Default(), 80, 12)
	failure(m, f, leftView, &fs.PathError{Op: "open", Path: "/x", Err: syscall.EACCES})
	if got := plainLines(m)[4]; !strings.Contains(got, "cannot read: permission denied") {
		t.Errorf("pane: %q", got)
	}
}

// A result of an open left since is dropped.
func TestOldResultsAreDropped(t *testing.T) {
	m, f := loaded(t)
	old := f.gens[leftView]
	press(m, "enter")
	m.Update(eventMsg{View: leftView, Gen: old, Listing: model.Listing{Entries: []model.Entry{file("stale", 1)}}})
	if len(m.panes[0].tab().rows()) != 0 || m.panes[0].tab().loaded {
		t.Errorf("an old result was shown: %+v", m.panes[0].tab().rows())
	}
}

// Once moved, the cursor stays on its file when rows come and go before
// it; until then it stays on its row.
func TestCursorFollowsTheName(t *testing.T) {
	m, f := loaded(t)
	es := fixture()
	press(m, "j", "j", "j") // build.sh
	result(m, f, leftView, append(es, dir("aaa"), file("AAA.txt", 1))...)
	if got := cursorName(m, 0); got != "build.sh" {
		t.Errorf("touched: the cursor is on %q", got)
	}

	// The right pane was not touched: its cursor keeps row 0.
	result(m, f, rightView, append(es, dir("aaa"))...)
	if got := cursorName(m, 1); got != "aaa" {
		t.Errorf("untouched: the cursor is on %q", got)
	}
}

// A file that goes away under the cursor stays, marked gone, until the
// cursor leaves it.
func TestGoneRow(t *testing.T) {
	m, f := loaded(t)
	press(m, "j", "j", "j") // build.sh
	without := slices.DeleteFunc(fixture(), func(e model.Entry) bool { return e.Name == "build.sh" })
	result(m, f, leftView, without...)
	r, _ := m.panes[0].tab().current()
	if r.Name != "build.sh" || !r.gone {
		t.Fatalf("the cursor is on %+v", r)
	}
	if got := plainLines(m)[2+5]; !strings.Contains(got, "build.sh (gone)") {
		t.Errorf("row: %q", got)
	}
	press(m, "space")
	if len(m.panes[0].tab().marks) != 0 {
		t.Error("a gone row was marked")
	}
	// Read again while still on it: it stays.
	result(m, f, leftView, without...)
	if r, _ := m.panes[0].tab().current(); !r.gone {
		t.Fatal("the gone row went while the cursor was on it")
	}
	press(m, "j")
	if got := cursorName(m, 0); got != "photo.heic" {
		t.Errorf("after leaving, the cursor is on %q", got)
	}
	if len(m.panes[0].tab().rows()) != len(without) {
		t.Errorf("the gone row stays: %d rows", len(m.panes[0].tab().rows()))
	}
	// It comes back: no longer gone.
	press(m, "k")
	result(m, f, leftView, fixture()...)
	if r, _ := m.panes[0].tab().current(); r.gone || r.Name != "bin" {
		t.Errorf("cursor on %+v", r)
	}
}

// space marks and moves down; the bottom edge counts the marks and their
// size, and marks of files gone are dropped.
func TestMarks(t *testing.T) {
	m, f := loaded(t)
	press(m, "G", "k", "k", "k", "space", "space") // README.md, red^[[31m.txt
	if got := len(m.panes[0].tab().marks); got != 2 {
		t.Fatalf("%d marks", got)
	}
	if got := plainLines(m)[16]; !strings.Contains(got, "2 marked 4.0K") {
		t.Errorf("bottom edge: %q", got)
	}
	result(m, f, leftView, slices.DeleteFunc(fixture(), func(e model.Entry) bool { return e.Name == "README.md" })...)
	if got := len(m.panes[0].tab().marks); got != 1 {
		t.Errorf("%d marks after one went", got)
	}
	press(m, "backspace")
	if len(m.panes[0].tab().marks) != 0 {
		t.Error("marks kept in another directory")
	}
}

// retry reads the active pane again.
func TestRetry(t *testing.T) {
	m, f := loaded(t)
	press(m, "R")
	if f.reloads != 1 {
		t.Errorf("%d reloads", f.reloads)
	}
}

// A name is shown with its control characters visible and in NFC, and the
// cursor follows it by its name on the disk.
func TestNamesAreShownSafely(t *testing.T) {
	m, _ := loaded(t)
	out := m.render()
	if strings.Contains(out, "red\x1b[31m") {
		t.Error("an escape sequence in a name reached the terminal")
	}
	text := ansi.Strip(out)
	for _, want := range []string{"red^[[31m.txt", "がぎ.txt"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not shown", want)
		}
	}
}

// Rows are directories first, then by name without regard to case.
func TestOrder(t *testing.T) {
	var got []string
	for _, r := range arrange(rowsOf([]model.Entry{file("b", 0), file("A", 0), dir("z"), file("a", 0), dir("Y")}), DefaultSort, true) {
		got = append(got, r.Name)
	}
	if want := []string{"Y", "z", "A", "a", "b"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestThumbAt(t *testing.T) {
	for _, tt := range []struct{ first, room, total, length, from, to int }{
		{0, 10, 100, 8, 0, 1},
		{90, 10, 100, 8, 7, 8},
		{1, 10, 100, 8, 1, 2},
		{89, 10, 100, 8, 6, 7},
		{0, 10, 12, 8, 0, 7},
		{2, 10, 12, 8, 1, 8},
	} {
		from, to := thumbAt(tt.first, tt.room, tt.total, tt.length)
		if from != tt.from || to != tt.to {
			t.Errorf("thumbAt(%d, %d, %d, %d) = %d, %d, want %d, %d", tt.first, tt.room, tt.total, tt.length, from, to, tt.from, tt.to)
		}
	}
}

func TestTilde(t *testing.T) {
	for _, tt := range []struct{ path, home, want string }{
		{"/home/me/src", "/home/me", "~/src"},
		{"/home/me", "/home/me", "~"},
		{"/home/meow", "/home/me", "/home/meow"},
		{"/srv", "", "/srv"},
	} {
		if got := tilde(tt.path, tt.home); got != tt.want {
			t.Errorf("tilde(%q, %q) = %q, want %q", tt.path, tt.home, got, tt.want)
		}
	}
}

func TestHuman(t *testing.T) {
	for n, want := range map[int64]string{0: "0B", 1023: "1023B", 1024: "1.0K", 1536: "1.5K", 31_000_000: "29.6M", 1 << 50: "1024.0T"} {
		if got := human(n); got != want {
			t.Errorf("human(%d) = %q, want %q", n, got, want)
		}
	}
}

// A light background switches to the light theme.
func TestBackground(t *testing.T) {
	m, _ := loaded(t)
	dark := m.render()
	m.Update(tea.BackgroundColorMsg{Color: lipgloss.Color("#ffffff")})
	if m.render() == dark {
		t.Error("the light theme draws as the dark one")
	}
	if m.Init() == nil {
		t.Error("nothing is asked for at start")
	}
}

// The log area shows the latest records as the file has them, without the
// run's ID; a short terminal has none.
func TestLogArea(t *testing.T) {
	recs := logging.NewRecords(10, func() time.Time { return clock })
	log := slog.New(recs.Handler(slog.LevelDebug)).With(logging.KeyRun, "r1")
	for i := range 5 {
		log.Info("read", logging.KeyDir, "/home/me/src", "n", i)
	}
	log.Warn("slow", logging.KeyErr, "timeout")
	log.Info("job", logging.KeyPaths, "/home/me/a\n/home/me/b")
	m, _ := loaded(t, func(s *Settings) { s.Records = recs })
	text := strings.Join(plainLines(m), "\n")
	if strings.Contains(text, "n=0") || strings.Contains(text, "n=1") || strings.Contains(text, "n=2") || !strings.Contains(text, "n=3") {
		t.Errorf("not the latest records:\n%s", text)
	}
	if !strings.Contains(text, "WARN  slow  err=timeout") || !strings.Contains(text, "dir=~/src") || strings.Contains(text, "r1") || !strings.Contains(text, "paths=~/a, ~/b") {
		t.Errorf("a record is not as expected:\n%s", text)
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: logMinHeight - 1})
	if strings.Contains(strings.Join(plainLines(m), "\n"), "WARN") {
		t.Error("a short terminal shows the log area")
	}
}

// The screen as drawn, characters and colors, in every theme.
func TestGolden(t *testing.T) {
	recs := logging.NewRecords(10, func() time.Time { return clock })
	log := slog.New(recs.Handler(slog.LevelDebug))
	log.Debug("read", logging.KeyDir, "/home/me/src/tfx", "entries", 9)
	log.Info("start", logging.KeyVersion, "dev")
	log.Warn("not watched; polled", logging.KeyDir, "/home/me/src/tfx")
	log.Error("cannot read", logging.KeyErr, "permission denied")
	withLog := func(s *Settings) { s.Records = recs; s.Trash = []string{"/usr/local/bin/gomi", "{paths}"} }

	for _, name := range theme.Names() {
		t.Run(name, func(t *testing.T) {
			m, _ := loaded(t, withLog, func(s *Settings) { s.ThemeDark = name })
			press(m, "j", "j", "j", "space", "space")
			press(m, "tab", "G")
			golden(t, "panes-"+name, m)
		})
	}
	t.Run("light background", func(t *testing.T) {
		m, _ := loaded(t, withLog)
		m.Update(tea.BackgroundColorMsg{Color: lipgloss.Color("#eff1f5")})
		golden(t, "panes-light", m)
	})
	t.Run("scrolled", func(t *testing.T) {
		m, f := start(t, keymap.Default(), 80, 16)
		var es []model.Entry
		for i := range 40 {
			es = append(es, file("file-"+strconv.Itoa(100+i)+".txt", int64(i*1000)))
		}
		result(m, f, leftView, es...)
		failure(m, f, rightView, &fs.PathError{Op: "open", Path: "/x", Err: syscall.EACCES})
		press(m, "ctrl+d", "ctrl+d")
		golden(t, "scrolled", m)
	})
	t.Run("gone", func(t *testing.T) {
		m, f := loaded(t)
		press(m, "j", "j", "j")
		result(m, f, leftView, slices.DeleteFunc(fixture(), func(e model.Entry) bool { return e.Name == "build.sh" })...)
		golden(t, "gone", m)
	})
}

func golden(t *testing.T, name string, m *Model) {
	t.Helper()
	got := normalize(t, m.render())
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/tui -update)", err)
	}
	if !sameView(got, string(want)) {
		t.Errorf("%s differs from %s (run go test ./internal/tui -update to accept):\n%s", name, path, got)
	}
}

// No text box takes typing yet, so the terminal's cursor is hidden: an
// input method would show what is composed wherever it stands.
func TestNoCursorWhileNothingIsTyped(t *testing.T) {
	m, _ := loaded(t)
	if c := m.View().Cursor; c != nil {
		t.Errorf("cursor at %+v", c)
	}
}

// inputPackages make text boxes that draw a cursor of their own unless
// told not to.
var inputPackages = map[string]bool{
	"charm.land/bubbles/v2/textarea":  true,
	"charm.land/bubbles/v2/textinput": true,
}

// TestTextBoxesFromNewInput fails on a text box made, or its cursor
// changed, outside newInput, the one place to make them, which leaves the
// cursor to the terminal: a box that draws its own makes an input method
// show the text being composed away from it.
func TestTextBoxesFromNewInput(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := gotoken.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, im := range f.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			if !inputPackages[p] {
				continue
			}
			name := p[strings.LastIndex(p, "/")+1:]
			if im.Name != nil {
				name = im.Name.Name
			}
			names[name] = true
		}
		for _, decl := range f.Decls {
			if fd, ok := decl.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "newInput" {
				continue
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); ok && names[x.Name] && sel.Sel.Name == "New" {
					t.Errorf("%s: a text box is made with newInput", fset.Position(n.Pos()))
				}
				if sel.Sel.Name == "SetVirtualCursor" {
					t.Errorf("%s: only newInput sets where a text box's cursor is drawn", fset.Position(n.Pos()))
				}
				return true
			})
		}
	}
}

// l enters the directory under the cursor and h goes up, as enter and
// backspace do.
func TestHAndL(t *testing.T) {
	m, f := loaded(t)
	press(m, "j", "l")
	if f.last(leftView) != "/home/me/src/tfx/src" {
		t.Fatalf("l opened %q", f.last(leftView))
	}
	result(m, f, leftView, file("main.go", 100))
	press(m, "h")
	if f.last(leftView) != "/home/me/src/tfx" {
		t.Fatalf("h opened %q", f.last(leftView))
	}
	result(m, f, leftView, fixture()...)
	if got := cursorName(m, 0); got != "src" {
		t.Errorf("back up with h, the cursor is on %q", got)
	}
}

// hasMark says the entry named n of p's directory is marked.
func hasMark(p *tab, n string) bool { return p.marks[filepath.Join(p.path, n)] }
