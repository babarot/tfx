package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/migemo"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// withFd is a screen where fd was found.
func withFd(s *Settings) { s.Finder = true }

// drive runs cmd as Bubble Tea would, the narrowings it starts among
// what it runs, each followed by what it starts next.
func drive(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			drive(m, c)
		}
	case narrowedMsg:
		drive(m, m.update(msg))
	case tea.QuitMsg, tickMsg, nil:
	default:
		m.Update(msg)
	}
}

// typeIn types keys into the popup open, running what they start.
func typeIn(m *Model, keys ...string) {
	for _, k := range keys {
		drive(m, m.key(keyOf(k)))
	}
}

// finderOf is the finder open; it fails the test when none is.
func finderOf(t *testing.T, m *Model) *finderPopup {
	t.Helper()
	f, ok := m.pop.(*finderPopup)
	if !ok {
		t.Fatalf("the finder is not open: %T", m.pop)
	}
	return f
}

// found sends the finder what fd found, for the find of gen.
func found(m *Model, gen uint64, done bool, paths ...string) {
	var fs []engine.Found
	for _, p := range paths {
		fs = append(fs, engine.Found{Path: strings.TrimSuffix(p, "/"), Dir: strings.HasSuffix(p, "/")})
	}
	drive(m, m.findEvent(engine.Finding{Gen: gen, Found: fs, Done: done}))
}

// listed are the paths the finder lists, in order.
func listed(f *finderPopup) []string {
	var out []string
	for i := range f.matched() {
		out = append(out, f.candidateAt(i).path)
	}
	return out
}

// openedFinder is a screen with the finder open on the left pane.
func openedFinder(t *testing.T, opts ...startOpt) (*Model, *fakeEngine, *finderPopup) {
	t.Helper()
	m, f := loaded(t, append([]startOpt{withFd}, opts...)...)
	press(m, "f")
	return m, f, finderOf(t, m)
}

// f opens the finder on the tab's directory, with the hidden files where
// the tab shows them; the counts and the turning mark show while fd runs,
// and go when it ends.
func TestFinderOpens(t *testing.T) {
	m, f, fp := openedFinder(t)
	if len(f.finds) != 1 || f.finds[0].dir != home || f.finds[0].hidden {
		t.Fatalf("finds %+v", f.finds)
	}
	found(m, fp.gen, false, "docs/", "docs/a.txt", "src/main.go")
	s := screen(m)
	if !strings.Contains(s, "find in ~/src/tfx") || !strings.Contains(s, "3/3 ⠋") || !strings.Contains(s, "docs/a.txt") {
		t.Errorf("the finder:\n%s", s)
	}
	found(m, fp.gen, true)
	if s := screen(m); !strings.Contains(s, "3/3 ") || strings.Contains(s, "3/3 ⠋") {
		t.Errorf("the mark still turns once fd is done:\n%s", s)
	}

	m, f, _ = openedFinder(t, func(s *Settings) { s.ShowHidden = true })
	if !f.finds[0].hidden {
		t.Error("--hidden is not asked for where the hidden files are shown")
	}
	press(m, "esc")
	press(m, ".")
	press(m, "f")
	if f.finds[1].hidden {
		t.Error("hidden files asked for once they are hidden")
	}
}

// What another find sent is dropped; closing the finder, or opening it
// again, stops its find.
func TestFinderGenerations(t *testing.T) {
	m, f, fp := openedFinder(t)
	found(m, fp.gen-1, false, "old.txt")
	if len(fp.cands) != 0 {
		t.Errorf("took another find's: %q", listed(fp))
	}
	press(m, "esc")
	if m.pop != nil || !slices.Equal(f.findStops, []uint64{fp.gen}) {
		t.Errorf("closing stops %v, popup %T", f.findStops, m.pop)
	}
	press(m, "f")
	again := finderOf(t, m)
	found(m, fp.gen, false, "stale.txt")
	if again.gen == fp.gen || len(again.cands) != 0 {
		t.Errorf("the finder opened again took the first's: %q", listed(again))
	}
}

// Typing narrows the list, best first; a narrowing of what was typed
// before ends late and is dropped.
func TestFinderNarrows(t *testing.T) {
	m, _, fp := openedFinder(t)
	found(m, fp.gen, true, "main/readme.md", "cmd/tfx/main.go", "docs/", "m_a_i_n.txt")
	typeIn(m, "m", "a", "i", "n")
	if got, want := listed(fp), []string{"cmd/tfx/main.go", "m_a_i_n.txt", "main/readme.md"}; !slices.Equal(got, want) {
		t.Errorf("narrowed %q, want %q", got, want)
	}
	if s := screen(m); !strings.Contains(s, "3/4") {
		t.Errorf("the counts:\n%s", s)
	}

	// A narrowing of "mai" ends after "main" was typed.
	typeIn(m, "backspace")
	slow := m.key(keyOf("n"))
	typeIn(m, "esc", "d", "c")
	drive(m, slow)
	if got := listed(fp); !slices.Equal(got, []string{"docs"}) {
		t.Errorf("a late narrowing was taken: %q", got)
	}
	typeIn(m, "z", "z")
	if s := screen(m); !strings.Contains(s, "(nothing matches)") {
		t.Errorf("nothing matches:\n%s", s)
	}
}

// As more comes in, the cursor stays on the path it is on, even when a
// better match comes above it.
func TestFinderCursorStays(t *testing.T) {
	m, _, fp := openedFinder(t)
	found(m, fp.gen, false, "a/xmxaxixn.txt", "b/xmxaxixnx.txt")
	typeIn(m, "m", "a", "i", "n")
	typeIn(m, "down")
	if c := fp.candidateAt(fp.sel); c.path != "b/xmxaxixnx.txt" {
		t.Fatalf("cursor on %q", c.path)
	}
	found(m, fp.gen, true, "main.go", "c/main.txt")
	if c := fp.candidateAt(fp.sel); c.path != "b/xmxaxixnx.txt" {
		t.Errorf("the cursor moved to %q in %q", c.path, listed(fp))
	}
	if fp.sel != 3 {
		t.Errorf("the better matches are not above it: %q", listed(fp))
	}
}

// A narrowing for what is typed, running when more comes, is taken, and
// the rest narrowed after it.
func TestFinderNarrowsWhatCameMeanwhile(t *testing.T) {
	m, _, fp := openedFinder(t)
	found(m, fp.gen, false, "a.txt")
	pending := m.key(keyOf("t"))
	found(m, fp.gen, true, "b.txt", "c.md")
	drive(m, pending)
	if got := listed(fp); !slices.Equal(got, []string{"a.txt", "b.txt"}) {
		t.Errorf("listed %q", got)
	}
}

// Typed in romaji with the dictionary, Japanese names match too.
func TestFinderMigemo(t *testing.T) {
	m, _, fp := openedFinder(t)
	d, err := migemo.Load(strings.NewReader("しゃしん\t写真\n"))
	if err != nil {
		t.Fatal(err)
	}
	m.dict = d
	found(m, fp.gen, true, "旅行/写真.jpg", "notes.txt")
	typeIn(m, "s", "y", "a", "s", "i", "n")
	if got := listed(fp); !slices.Equal(got, []string{"旅行/写真.jpg"}) {
		t.Errorf("listed %q", got)
	}
}

// A file chosen takes the tab to its directory with the cursor on it.
func TestFinderGoesToAFile(t *testing.T) {
	m, f, fp := openedFinder(t)
	found(m, fp.gen, true, "docs/", "docs/guide/", "docs/guide/a.txt")
	typeIn(m, "a", ".", "t")
	typeIn(m, "enter")
	if m.pop != nil {
		t.Fatalf("the finder is still open: %T", m.pop)
	}
	if got := f.last(leftView); got != home+"/docs/guide" {
		t.Fatalf("opened %q", got)
	}
	result(m, f, leftView, file("b.txt", 1), file("a.txt", 2))
	if got := cursorName(m, 0); got != "a.txt" {
		t.Errorf("cursor on %q", got)
	}
	if !slices.Contains(f.findStops, fp.gen) {
		t.Error("going there did not stop fd")
	}
}

// A file in the tab's own directory takes the cursor there, without
// reading it again.
func TestFinderGoesToAFileHere(t *testing.T) {
	m, f, fp := openedFinder(t)
	found(m, fp.gen, true, "README.md", "docs/")
	typeIn(m, "r", "e", "a", "d", "enter")
	if n := len(f.opened[leftView]); n != 1 {
		t.Errorf("read again: %q", f.opened[leftView])
	}
	if got := cursorName(m, 0); got != "README.md" {
		t.Errorf("cursor on %q", got)
	}
}

// A directory chosen is entered.
func TestFinderEntersADirectory(t *testing.T) {
	m, f, fp := openedFinder(t)
	found(m, fp.gen, true, "docs/", "docs/guide/")
	typeIn(m, "g", "u", "i", "enter")
	if got := f.last(leftView); got != home+"/docs/guide" {
		t.Errorf("opened %q", got)
	}
}

// A file gone by the time its directory is read is told of; the cursor
// stays in the directory.
func TestFinderAFileGone(t *testing.T) {
	m, f, fp := openedFinder(t)
	found(m, fp.gen, true, "docs/a.txt")
	typeIn(m, "enter")
	result(m, f, leftView, file("b.txt", 1))
	if f.last(leftView) != home+"/docs" || cursorName(m, 0) != "b.txt" {
		t.Errorf("in %q on %q", f.last(leftView), cursorName(m, 0))
	}
	if s := screen(m); !strings.Contains(s, "a.txt is gone") {
		t.Errorf("not told:\n%s", s)
	}
}

// Enter pressed before the list is narrowed by what is typed goes once it
// is, to what it narrows to.
func TestFinderEnterWaitsForTheNarrowing(t *testing.T) {
	m, f, fp := openedFinder(t)
	found(m, fp.gen, true, "a.txt", "docs/")
	pending := m.key(keyOf("d"))
	typeIn(m, "enter")
	if m.pop == nil {
		t.Fatal("went before the list was narrowed")
	}
	drive(m, pending)
	if got := f.last(leftView); got != home+"/docs" {
		t.Errorf("opened %q", got)
	}
}

// In a tree, a file under the tab's directory is shown in place: the
// directories down to it open, and the cursor goes to it once they are
// read.
func TestFinderInATree(t *testing.T) {
	m, f, fp := openedFinder(t, func(s *Settings) { s.Tree = true })
	found(m, fp.gen, true, "docs/guide/intro.md")
	typeIn(m, "enter")
	if m.pop != nil {
		t.Fatalf("still open: %s", fp.note)
	}
	p := m.panes[0].tab()
	if f.last(leftView) != home || p.opened[home+"/docs"] == nil || p.opened[home+"/docs/guide"] == nil {
		t.Fatalf("opened %v", f.opened)
	}
	// The deeper comes first: the cursor waits for every level.
	result(m, f, opened(t, m, 0, home+"/docs/guide"), file("intro.md", 3), file("next.md", 4))
	if cursorPath(m, 0) == home+"/docs/guide/intro.md" {
		t.Error("the cursor is on a row not shown")
	}
	result(m, f, opened(t, m, 0, home+"/docs"), docsEntries()...)
	if got := cursorPath(m, 0); got != home+"/docs/guide/intro.md" {
		t.Errorf("cursor on %q", got)
	}

	// Outside the tab's directory, its directory becomes the tab's.
	if why := m.goFound(p, "/elsewhere/x/y.txt", false); why != "" {
		t.Fatal(why)
	}
	if f.last(leftView) != "/elsewhere/x" || len(p.opened) != 0 {
		t.Errorf("opened %q, still open %v", f.last(leftView), p.opened)
	}
}

// In a tree, a chosen directory opens in place, and a choice that would
// open more than a tab keeps is refused in the finder.
func TestFinderTreeCaps(t *testing.T) {
	m, _, fp := openedFinder(t, func(s *Settings) { s.Tree = true })
	deep := strings.Repeat("d/", maxOpenLocal+1) + "x.txt"
	found(m, fp.gen, true, "docs/guide/", deep)
	typeIn(m, "x", ".", "t", "enter")
	if m.pop == nil || !strings.Contains(fp.note, "fold some first") {
		t.Fatalf("not refused: %q", fp.note)
	}
	if s := screen(m); !strings.Contains(s, "fold some first") {
		t.Errorf("not said:\n%s", s)
	}
	typeIn(m, "esc", "g", "u", "i", "enter")
	p := m.panes[0].tab()
	if p.opened[home+"/docs/guide"] == nil {
		t.Errorf("the directory chosen is not open: %v", p.opened)
	}
}

// Without fd, and inside a zip, the finder is refused; on a network
// volume it runs, and says it walks the share.
func TestFinderRefusals(t *testing.T) {
	m, f := loaded(t)
	press(m, "f")
	if m.pop != nil || len(f.finds) != 0 || !strings.Contains(screen(m), "fd is not found") {
		t.Errorf("without fd:\n%s", screen(m))
	}

	m, f = withZip(t)
	m.set.Finder = true
	inZip(t, m, f)
	press(m, "f")
	if m.pop != nil || len(f.finds) != 0 || !strings.Contains(screen(m), "inside an archive") {
		t.Errorf("in a zip:\n%s", screen(m))
	}

	m, f = start(t, keymap.Default(), 100, 24, withFd)
	m.Update(eventMsg{View: leftView, Gen: f.gens[leftView], Listing: model.Listing{Path: f.last(leftView),
		Volume: model.Volume{FSType: "smbfs", MountPoint: "/Volumes/share", Network: true}, Entries: fixture()}})
	press(m, "f")
	if len(f.finds) != 1 || !strings.Contains(screen(m), "fd walks the share itself") {
		t.Errorf("on a share: %+v\n%s", f.finds, screen(m))
	}
}

// fd's failure is said in the finder.
func TestFinderFailure(t *testing.T) {
	m, _, fp := openedFinder(t)
	drive(m, m.findEvent(engine.Finding{Gen: fp.gen, Done: true, Err: errFake("exit status 1: bad")}))
	if s := screen(m); !strings.Contains(s, "fd: exit status 1: bad") {
		t.Errorf("not said:\n%s", s)
	}
	drive(m, m.findEvent(engine.Finding{Gen: fp.gen, Done: true, Capped: true}))
	if s := screen(m); !strings.Contains(s, "the first 100,000 entries only") {
		t.Errorf("the cap is not said:\n%s", s)
	}
}

type errFake string

func (e errFake) Error() string { return string(e) }

// The finder as drawn.
func TestFinderGolden(t *testing.T) {
	m, _, fp := openedFinder(t)
	found(m, fp.gen, false, "cmd/tfx/", "cmd/tfx/main.go", "internal/tui/finder.go", "docs/demo.gif",
		"internal/fuzzy/fuzzy.go", "README.md", "release.tar.gz")
	typeIn(m, "f", "i", "n")
	golden(t, "finder", m)
}

func TestCommas(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 100000: "100,000", 1234567: "1,234,567"} {
		if got := commas(n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
}

// Enter pressed before the list is narrowed is taken back by what comes
// after it: esc clearing what is typed, more typing, or a move of the
// cursor. Nothing is gone to when the narrowing ends.
func TestFinderEnterTakenBack(t *testing.T) {
	for _, after := range [][]string{{"esc"}, {"x"}, {"down"}} {
		m, f, fp := openedFinder(t)
		found(m, fp.gen, true, "zeta.txt", "alpha/", "beta.txt", "bat.txt")
		pending := m.key(keyOf("b"))
		typeIn(m, "enter")
		var more []tea.Cmd
		for _, k := range after {
			more = append(more, m.key(keyOf(k)))
		}
		drive(m, pending)
		for _, c := range more {
			drive(m, c)
		}
		if m.pop == nil || len(f.opened[leftView]) != 1 || cursorName(m, 0) != "docs" {
			t.Errorf("after %q: went to %q, popup %T", after, f.last(leftView), m.pop)
		}
	}
}

// The cap on directories open on a network volume holds in a tree whose
// own directory is local, where the directories opened are on a share
// mounted under it.
func TestFinderTreeNetworkCap(t *testing.T) {
	m, f, _ := openedFinder(t, func(s *Settings) { s.Tree = true })
	press(m, "esc")
	onto(t, m, "docs")
	press(m, "l")
	v := opened(t, m, 0, home+"/docs")
	m.Update(eventMsg{View: v, Gen: f.gens[v], Listing: model.Listing{Path: home + "/docs",
		Volume: model.Volume{FSType: "smbfs", MountPoint: home + "/docs", Network: true}, Entries: docsEntries()}})
	press(m, "f")
	fp := finderOf(t, m)
	found(m, fp.gen, true, "docs/1/2/3/4/5/6/7/8/x.txt")
	typeIn(m, "enter")
	if m.pop == nil || !strings.Contains(fp.note, "on a network volume") {
		t.Errorf("not refused: %q", fp.note)
	}
}

// A click takes the cursor from the entry the finder chose, as a key does:
// what is read after does not move it there.
func TestFinderClickTakesTheSeek(t *testing.T) {
	m, f, fp := openedFinder(t, func(s *Settings) { s.Tree = true })
	found(m, fp.gen, true, "docs/a.txt")
	typeIn(m, "enter")
	// build.sh of the left pane, below the row read under docs.
	for y, l := range plainLines(m) {
		if x := strings.Index(l, "build.sh"); x >= 0 && x < m.leftWidth() {
			click(m, ansi.StringWidth(l[:x]), y)
			break
		}
	}
	if p := m.panes[0].tab(); p.seek != "" {
		t.Fatalf("seek %q after a click", p.seek)
	}
	result(m, f, opened(t, m, 0, home+"/docs"), docsEntries()...)
	if got := cursorName(m, 0); got != "build.sh" {
		t.Errorf("cursor on %q", got)
	}
}

// A tree that hides the hidden files does not open a hidden directory to
// show what the finder chose in it.
func TestFinderTreeHidden(t *testing.T) {
	m, _, fp := openedFinder(t, func(s *Settings) { s.Tree = true })
	found(m, fp.gen, true, ".config/tfx/config.toml")
	typeIn(m, "enter")
	if p := m.panes[0].tab(); m.pop == nil || fp.note != ".config is hidden in this tab" || len(p.opened) != 0 {
		t.Errorf("note %q, open %v", fp.note, p.opened)
	}
}
