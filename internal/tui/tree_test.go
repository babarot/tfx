package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// home is the directory the panes of the tests start in.
const home = "/home/me/src/tfx"

// treeOf is a screen whose panes show the fixture as trees.
func treeOf(t *testing.T, opts ...startOpt) (*Model, *fakeEngine) {
	t.Helper()
	return loaded(t, append([]startOpt{func(s *Settings) { s.Tree = true }}, opts...)...)
}

// docsEntries are what docs, the first row of the fixture, holds.
func docsEntries() []model.Entry {
	es := []model.Entry{dir("guide"), file("a.txt", 1), file("README.md", 2)}
	for i := range es {
		es[i].Inode = uint64(200 + i)
	}
	return es
}

// opened is the view of dir, open in the tree of pane i.
func opened(t *testing.T, m *Model, i int, dir string) engine.View {
	t.Helper()
	d := m.panes[i].tab().opened[dir]
	if d == nil {
		t.Fatalf("%s is not open in pane %d", dir, i)
	}
	return d.view
}

// unfoldDocs opens docs in the left pane's tree and sends what it holds.
func unfoldDocs(t *testing.T, m *Model, f *fakeEngine) engine.View {
	t.Helper()
	onto(t, m, "docs")
	press(m, "l")
	v := opened(t, m, 0, home+"/docs")
	result(m, f, v, docsEntries()...)
	return v
}

// cursorPath is the path under the cursor of pane i.
func cursorPath(m *Model, i int) string {
	r, ok := m.panes[i].tab().current()
	if !ok {
		return ""
	}
	return r.path()
}

// l opens a directory in place, under a loading row until it is read,
// each level indented and in the tab's order; the bottom edge says tree.
func TestTreeUnfolds(t *testing.T) {
	m, f := treeOf(t)
	onto(t, m, "docs")
	press(m, "l")
	v := opened(t, m, 0, home+"/docs")
	if f.last(v) != home+"/docs" || v == leftView || v == rightView {
		t.Fatalf("opened %q in view %d", f.last(v), v)
	}
	if s := screen(m); !strings.Contains(s, "▾ docs/") || !strings.Contains(s, "reading…") || !strings.Contains(s, "▸ src/") || !strings.Contains(s, " tree ") {
		t.Errorf("unfolding:\n%s", s)
	}
	result(m, f, v, docsEntries()...)
	want := []string{"docs", "guide", "a.txt", "README.md", "src"}
	if got := rowNames(m, 0); !slices.Equal(got[:5], want) {
		t.Errorf("rows %q", got)
	}
	s := screen(m)
	for _, l := range []string{"▾ docs/", "  ▸ guide/", "    a.txt"} {
		if !strings.Contains(s, l) {
			t.Errorf("no %q:\n%s", l, s)
		}
	}
	if cursorPath(m, 0) != home+"/docs" {
		t.Errorf("the cursor went to %q", cursorPath(m, 0))
	}
	// l again goes into it; h goes back to its row, then folds it.
	press(m, "l")
	if cursorPath(m, 0) != home+"/docs/guide" {
		t.Errorf("l on an open directory: %q", cursorPath(m, 0))
	}
	press(m, "j", "h")
	if cursorPath(m, 0) != home+"/docs" {
		t.Errorf("h in it: %q", cursorPath(m, 0))
	}
	press(m, "h")
	if m.panes[0].tab().opened[home+"/docs"] != nil || !slices.Contains(f.forgotten, v) {
		t.Errorf("h on it did not fold it: forgotten %v", f.forgotten)
	}
	// At the top, h goes up as parent does.
	press(m, "h")
	if f.last(leftView) != "/home/me/src" {
		t.Errorf("h at the top opened %q", f.last(leftView))
	}
}

// enter makes a directory open in the tree the tab's, and every view
// open in the tree is forgotten.
func TestTreeEnterMakesTheRoot(t *testing.T) {
	m, f := treeOf(t)
	v := unfoldDocs(t, m, f)
	onto(t, m, "guide")
	press(m, "enter")
	if f.last(leftView) != home+"/docs/guide" || !slices.Contains(f.forgotten, v) || len(m.panes[0].tab().opened) != 0 {
		t.Errorf("enter opened %q, forgot %v", f.last(leftView), f.forgotten)
	}
}

// The loading row is no entry: with the cursor on it and nothing marked,
// no key of the pane, and no action of the config file, makes the
// directory being read, or the tab's, the target of a file operation.
func TestTheLoadingRowIsNoTarget(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(t.TempDir(), "out")
	actions := []Action{
		{Key: "a", Name: "one", Run: args(out, "{path}")},
		{Key: "b", Name: "all", Run: args(out, "{paths}")},
		{Key: "z", Name: "name", Run: args(out, "{name}")},
	}
	keys := []string{"a", "b", "z"}
	for _, a := range keymap.Default().Actions(keymap.ScopePane) {
		if ks := keymap.Default().Keys(a); len(ks) > 0 {
			keys = append(keys, ks[0])
		}
	}
	docs := filepath.Join(root, "docs")
	for _, k := range keys {
		t.Run(k, func(t *testing.T) {
			_ = os.Remove(out)
			m, f := start(t, keymap.Default(), 100, 24, func(s *Settings) {
				s.Dir, s.Actions, s.Tree = root, actions, true
				s.Trash, s.Open, s.Editor = args(out, "{paths}"), args(out, "{paths}"), args(out, "{paths}")
			})
			result(m, f, leftView, fixture()...)
			result(m, f, rightView, fixture()...)
			onto(t, m, "docs")
			press(m, "l", "j")
			p := m.panes[0].tab()
			if rs := p.rows(); !rs[p.cursor].loading {
				t.Fatalf("the cursor is on %+v", rs[p.cursor])
			}
			if _, ok := p.current(); ok {
				t.Fatal("a row is under the cursor on the loading row")
			}
			press(m, k, "y", "enter", "esc", "esc")
			bad := func(p string) bool { p = filepath.Clean(p); return p == root || p == docs || p == "." }
			for _, s := range f.started {
				for _, src := range s.Sources {
					if bad(src) {
						t.Errorf("a job on %s: %+v", src, s)
					}
				}
			}
			for _, r := range f.renames {
				t.Errorf("a rename: %v", r)
			}
			for mk := range p.marks {
				if bad(mk) {
					t.Errorf("marked %s", mk)
				}
			}
			if b, err := os.ReadFile(out); err == nil {
				for l := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
					if l == "" || bad(l) || l == "docs" {
						t.Errorf("a command was given %q", l)
					}
				}
			}
		})
	}
}

// On a loading row the bottom edge counts the entries alone, and puts no
// row number.
func TestTheLoadingRowIsNotCounted(t *testing.T) {
	m, _ := treeOf(t)
	onto(t, m, "docs")
	press(m, "l", "j")
	if s := screen(m); !strings.Contains(s, " 9 ╯") {
		t.Errorf("the count on a loading row:\n%s", s)
	}
}

// Hidden, a tab forgets the views of the directories open in its tree;
// shown again, it reads each again, and refuses every operation until all
// of them came whole. A directory gone since is folded, and one that
// cannot be read is folded too, with the marks in them.
func TestATreeShownAgain(t *testing.T) {
	m, f := treeOf(t)
	v := unfoldDocs(t, m, f)
	onto(t, m, "a.txt")
	press(m, "space")
	press(m, "t")
	if !slices.Contains(f.forgotten, v) {
		t.Fatalf("hidden, the tree's views are read: forgotten %v", f.forgotten)
	}
	result(m, f, leftView, fixture()...)
	press(m, "1")
	p := m.panes[0].tab()
	if f.last(v) != home+"/docs" || len(f.opened[v]) != 2 {
		t.Fatalf("shown again, docs is not read again: %v", f.opened[v])
	}
	press(m, "c")
	if len(f.started) != 0 || !strings.Contains(screen(m), "still reading") {
		t.Fatalf("copied while the tree is read: %+v", f.started)
	}
	result(m, f, leftView, fixture()...)
	press(m, "c")
	if len(f.started) != 0 {
		t.Fatalf("copied with the tab read and docs not: %+v", f.started)
	}
	partial(m, f, v, docsEntries()...)
	press(m, "c")
	if len(f.started) != 0 {
		t.Fatalf("copied with docs read by its names alone: %+v", f.started)
	}
	result(m, f, v, docsEntries()...)
	press(m, "c")
	if len(f.started) != 1 || !slices.Equal(f.started[0].Sources, []string{home + "/docs/a.txt"}) || f.started[0].Dest != home {
		t.Fatalf("once read, copied %+v", f.started)
	}
	if !p.tree || p.opened[home+"/docs"] == nil {
		t.Error("the tree was folded")
	}

	// A directory gone while the tab was hidden is folded.
	m, f = treeOf(t)
	unfoldDocs(t, m, f)
	onto(t, m, "a.txt")
	press(m, "space", "t")
	result(m, f, leftView, fixture()...)
	press(m, "1")
	result(m, f, leftView, fixture()[1:]...)
	p = m.panes[0].tab()
	if p.opened[home+"/docs"] != nil || len(p.marks) != 0 || p.stillReading() {
		t.Errorf("gone, docs is open %v, marks %v, reading %v", p.opened[home+"/docs"] != nil, p.marks, p.stillReading())
	}

	// One that cannot be read is folded.
	m, f = treeOf(t)
	v = unfoldDocs(t, m, f)
	onto(t, m, "a.txt")
	press(m, "space", "t")
	result(m, f, leftView, fixture()...)
	press(m, "1")
	result(m, f, leftView, fixture()...)
	failure(m, f, v, os.ErrPermission)
	p = m.panes[0].tab()
	if p.opened[home+"/docs"] != nil || len(p.marks) != 0 || p.stillReading() || cursorPath(m, 0) != home+"/docs" {
		t.Errorf("unreadable, docs is open %v, marks %v, reading %v, cursor on %q", p.opened[home+"/docs"] != nil, p.marks, p.stillReading(), cursorPath(m, 0))
	}
	if !strings.Contains(screen(m), "folded") {
		t.Errorf("not told:\n%s", screen(m))
	}
}

// A directory open in the tree whose row goes, turns into a file, or
// comes with another inode, is folded with the marks in it: its rows would
// stand for files of another directory. One whose inode is not known is
// not.
func TestTreeFoldsAReplacedDirectory(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(es []model.Entry) []model.Entry
		folded bool
	}{
		{"gone", func(es []model.Entry) []model.Entry { return es[1:] }, true},
		{"a file now", func(es []model.Entry) []model.Entry { es[0] = file("docs", 1); es[0].Inode = 100; return es }, true},
		{"another inode", func(es []model.Entry) []model.Entry { es[0].Inode = 999; return es }, true},
		{"no inode", func(es []model.Entry) []model.Entry { es[0].Inode = 0; return es }, false},
		{"the same", func(es []model.Entry) []model.Entry { return es }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, f := treeOf(t)
			v := unfoldDocs(t, m, f)
			onto(t, m, "a.txt")
			press(m, "space")
			onto(t, m, "a.txt")
			result(m, f, leftView, c.change(fixture())...)
			p := m.panes[0].tab()
			if folded := p.opened[home+"/docs"] == nil; folded != c.folded {
				t.Fatalf("folded %v", folded)
			}
			if !c.folded {
				if len(p.marks) != 1 || cursorPath(m, 0) != home+"/docs/a.txt" {
					t.Errorf("marks %v, cursor on %q", p.marks, cursorPath(m, 0))
				}
				return
			}
			if len(p.marks) != 0 || !slices.Contains(f.forgotten, v) {
				t.Errorf("marks %v, forgotten %v", p.marks, f.forgotten)
			}
			// The cursor was in it: it goes to its row, gone when it went.
			r, ok := p.current()
			if !ok || r.Name != "docs" || r.gone != (c.name == "gone") {
				t.Errorf("the cursor is on %+v", r)
			}
		})
	}
}

// A directory open under one that is replaced is folded with it.
func TestTreeFoldsUnderAReplacedDirectory(t *testing.T) {
	m, f := treeOf(t)
	unfoldDocs(t, m, f)
	onto(t, m, "guide")
	press(m, "l")
	g := opened(t, m, 0, home+"/docs/guide")
	result(m, f, g, file("deep.txt", 1))
	es := fixture()
	es[0].Inode = 999
	result(m, f, leftView, es...)
	if p := m.panes[0].tab(); len(p.opened) != 0 || !slices.Contains(f.forgotten, g) {
		t.Errorf("open %v, forgotten %v", p.opened, f.forgotten)
	}
}

// Folding takes away the marks in what it folds, and says so; back to a
// list, every directory open is folded.
func TestFoldingDropsMarks(t *testing.T) {
	m, f := treeOf(t)
	v := unfoldDocs(t, m, f)
	onto(t, m, "a.txt")
	press(m, "space")
	onto(t, m, "src")
	press(m, "space")
	onto(t, m, "docs")
	press(m, "h")
	p := m.panes[0].tab()
	if len(p.marks) != 1 || !hasMark(p, "src") || !strings.Contains(screen(m), "unmarked a file in docs/") {
		t.Errorf("marks %v:\n%s", p.marks, screen(m))
	}
	if !slices.Contains(f.forgotten, v) {
		t.Errorf("folded, docs is read: forgotten %v", f.forgotten)
	}
	v = unfoldDocs(t, m, f)
	onto(t, m, "a.txt")
	press(m, "space")
	press(m, "T")
	if p.tree || len(p.opened) != 0 || len(p.marks) != 1 || cursorPath(m, 0) != home+"/docs" || !slices.Contains(f.forgotten, v) {
		t.Errorf("back to a list: tree %v, open %v, marks %v, cursor %q", p.tree, p.opened, p.marks, cursorPath(m, 0))
	}
	if orderLabel(p) != "" || !strings.Contains(screen(m), "unmarked a file in the directories folded") {
		t.Errorf("the bottom edge says %q:\n%s", orderLabel(p), screen(m))
	}
}

// Hiding the hidden files folds a hidden directory open in the tree.
func TestHidingFoldsAHiddenDirectory(t *testing.T) {
	m, f := treeOf(t, func(s *Settings) { s.ShowHidden = true })
	result(m, f, leftView, hiddenFixture()...)
	onto(t, m, ".git")
	press(m, "l")
	v := opened(t, m, 0, home+"/.git")
	result(m, f, v, file("HEAD", 1))
	onto(t, m, "HEAD")
	press(m, "space", ".")
	if p := m.panes[0].tab(); len(p.opened) != 0 || len(p.marks) != 0 || !slices.Contains(f.forgotten, v) {
		t.Errorf("open %v, marks %v", p.opened, p.marks)
	}
}

// Renaming a directory open in the tree folds it first.
func TestRenamingAnOpenDirectoryFoldsIt(t *testing.T) {
	m, f := treeOf(t)
	v := unfoldDocs(t, m, f)
	onto(t, m, "docs")
	press(m, "r", "x", "enter")
	if len(f.renames) != 1 || f.renames[0] != [3]string{home, "docs", "docsx"} {
		t.Fatalf("renames %v", f.renames)
	}
	if p := m.panes[0].tab(); p.opened[home+"/docs"] != nil || !slices.Contains(f.forgotten, v) {
		t.Error("renamed while open")
	}
	// The cursor goes with it, by its inode.
	es := fixture()
	es[0].Name = "docsx"
	result(m, f, leftView, es...)
	if cursorPath(m, 0) != home+"/docsx" {
		t.Errorf("the cursor is on %q", cursorPath(m, 0))
	}
	// A file in a directory open is renamed in that directory.
	unfoldDocsx := func() {
		onto(t, m, "docsx")
		press(m, "l")
		result(m, f, opened(t, m, 0, home+"/docsx"), docsEntries()...)
	}
	unfoldDocsx()
	onto(t, m, "a.txt")
	press(m, "r", "b", "enter")
	if len(f.renames) != 2 || f.renames[1] != [3]string{home + "/docsx", "a.txt", "a.txtb"} {
		t.Errorf("renames %v", f.renames)
	}
}

// A copy or a move takes the paths of the rows marked, wherever they are
// in the tree, into the directory of the other tab, never one open in its
// tree; it is refused when a directory and something in it are marked, or
// two files of the same name from different directories.
func TestTreeTransfers(t *testing.T) {
	m, f := treeOf(t)
	unfoldDocs(t, m, f)
	onto(t, m, "a.txt")
	press(m, "space")
	onto(t, m, "build.sh")
	press(m, "space")
	// The other pane shows a tree with its cursor in a directory open.
	press(m, "tab")
	onto(t, m, "src")
	press(m, "l")
	result(m, f, opened(t, m, 1, home+"/src"), file("main.go", 1))
	onto(t, m, "main.go")
	press(m, "tab", "c")
	if len(f.started) != 1 || !slices.Equal(f.started[0].Sources, []string{home + "/docs/a.txt", home + "/build.sh"}) || f.started[0].Dest != home {
		t.Fatalf("copied %+v", f.started)
	}

	for _, c := range []struct {
		name  string
		marks []string
		why   string
	}{
		{"nested", []string{"docs", "a.txt"}, "docs/ and something in it are both marked"},
		{"same name", []string{"README.md", "README.md"}, "two marked files are named README.md"},
	} {
		m, f := treeOf(t)
		unfoldDocs(t, m, f)
		p := m.panes[0].tab()
		for _, n := range c.marks {
			for i, r := range p.rows() {
				if r.Name == n && !p.marks[r.path()] {
					p.moveTo(i)
					press(m, "space")
					break
				}
			}
		}
		if len(p.marks) != 2 {
			t.Fatalf("%s: marks %v", c.name, p.marks)
		}
		for _, k := range []string{"c", "m"} {
			press(m, k)
			if len(f.started) != 0 || !strings.Contains(screen(m), c.why) {
				t.Errorf("%s: %s not refused: %+v\n%s", c.name, k, f.started, screen(m))
			}
		}
	}
}

// A directory is made in the directory of the row under the cursor, and a
// zip extracted beside it.
func TestTreeMakesInTheRowsDirectory(t *testing.T) {
	m, f := treeOf(t)
	unfoldDocs(t, m, f)
	onto(t, m, "a.txt")
	press(m, "K", "n", "e", "w", "enter")
	if len(f.started) != 1 || f.started[0].Dest != home+"/docs/new" {
		t.Errorf("made %+v", f.started)
	}
	m, f = treeOf(t)
	onto(t, m, "docs")
	press(m, "l")
	result(m, f, opened(t, m, 0, home+"/docs"), file("x.zip", 1))
	onto(t, m, "x.zip")
	press(m, "U")
	if len(f.started) != 1 || f.started[0].Dest != home+"/docs" || f.started[0].Sources[0] != home+"/docs/x.zip:" {
		t.Errorf("extracted %+v", f.started)
	}
}

// A tab keeps open at most so many directories, fewer on a network
// volume, and says why it opens no more.
func TestTreeOpensSoMany(t *testing.T) {
	for _, network := range []bool{false, true} {
		m, f := treeOf(t)
		var es []model.Entry
		for i := range maxOpenLocal + 1 {
			es = append(es, dir(fmt.Sprintf("d%02d", i)))
		}
		m.Update(eventMsg{View: leftView, Gen: f.gens[leftView], Listing: model.Listing{Path: home, Volume: model.Volume{FSType: "smbfs", Network: network}, Entries: es}})
		p := m.panes[0].tab()
		for _, r := range slices.Clone(p.list) {
			m.openIn(p, r)
		}
		want, words := maxOpenLocal, "64 directories are open"
		if network {
			want, words = maxOpenNetwork, "8 directories on network volumes are open"
		}
		if len(p.opened) != want || !strings.Contains(screen(m), words) {
			t.Errorf("network %v: %d open:\n%s", network, len(p.opened), screen(m))
		}
	}
}

// On a zip, l shows it in the viewer: a zip is entered only by open, as
// the tab's directory.
func TestTreeZip(t *testing.T) {
	m, f := treeOf(t)
	result(m, f, leftView, append(fixture(), file("a.zip", 652))...)
	onto(t, m, "a.zip")
	press(m, "l")
	if m.view == nil || f.last(leftView) != home || len(m.panes[0].tab().opened) != 0 {
		t.Fatalf("l on a zip: viewer %v, opened %q", m.view != nil, f.last(leftView))
	}
	press(m, "esc")
	m.view = nil
	press(m, "enter")
	if f.last(leftView) != home+"/a.zip:" {
		t.Errorf("enter on a zip opened %q", f.last(leftView))
	}
}

// The search goes through the rows shown, those of the directories open
// among them.
func TestTreeSearch(t *testing.T) {
	m, f := treeOf(t)
	unfoldDocs(t, m, f)
	press(m, "g", "/", "g", "u", "i", "enter")
	if cursorPath(m, 0) != home+"/docs/guide" {
		t.Errorf("found %q", cursorPath(m, 0))
	}
}

// A click on the mark of a directory opens or folds it; a double click on
// its name makes it the tab's.
func TestTreeClicks(t *testing.T) {
	m, f := treeOf(t)
	m.render()
	x, y := find(t, m, "▸ docs/")
	click(m, x, y)
	if m.panes[0].tab().opened[home+"/docs"] == nil {
		t.Fatalf("a click on the mark did not open docs:\n%s", screen(m))
	}
	result(m, f, opened(t, m, 0, home+"/docs"), docsEntries()...)
	m.render()
	x, y = find(t, m, "▾ docs/")
	click(m, x, y)
	if m.panes[0].tab().opened[home+"/docs"] != nil {
		t.Fatal("a click on the mark did not fold docs")
	}
	m.render()
	x, y = find(t, m, "▸ src/")
	click(m, x+3, y)
	click(m, x+3, y)
	if f.last(leftView) != home+"/src" {
		t.Errorf("a double click on the name opened %q", f.last(leftView))
	}
}

// A new tab shows a list or a tree as [pane] view says.
func TestTreeFromTheSettings(t *testing.T) {
	m, _ := treeOf(t)
	press(m, "t")
	if !m.panes[0].tab().tree {
		t.Error("a new tab is not a tree")
	}
	m, _ = loaded(t)
	if m.panes[0].tab().tree || strings.Contains(screen(m), "▸") {
		t.Error("a list shows a tree")
	}
	press(m, "T")
	if !m.panes[0].tab().tree || !strings.Contains(screen(m), "▸ docs/") {
		t.Errorf("T does not show a tree:\n%s", screen(m))
	}
}

// Quitting forgets the views of every tree.
func TestQuittingClosesTrees(t *testing.T) {
	m, f := treeOf(t)
	v := unfoldDocs(t, m, f)
	press(m, "q")
	if !slices.Contains(f.forgotten, v) {
		t.Errorf("forgotten %v", f.forgotten)
	}
}

// How a tree is drawn: each level indented, the mark of a directory open
// or folded before its name, a file's name lined up with them, a loading
// row under a directory being read, and tree on the bottom edge.
func TestTreeGolden(t *testing.T) {
	m, f := treeOf(t)
	unfoldDocs(t, m, f)
	onto(t, m, "a.txt")
	press(m, "space")
	onto(t, m, "guide")
	press(m, "l")
	golden(t, "tree", m)
}

// A popup that would act on files in a directory folded since it opened
// is closed, and says why: accepted, it would act on files of the
// directory that took its place.
func TestAFoldClosesThePopupOnItsFiles(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	for _, c := range []struct {
		name string
		keys []string
	}{
		{"delete", []string{"D"}},
		{"rename", []string{"r"}},
		{"make a directory", []string{"K"}},
		{"an action asked first", []string{"a"}},
		{"open with the app", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, f := treeOf(t, func(s *Settings) {
				s.Actions = []Action{{Key: "a", Name: "act", Run: args(out, "{paths}"), Confirm: true}}
				s.Open = args(out, "{paths}")
			})
			unfoldDocs(t, m, f)
			onto(t, m, "a.txt")
			if c.keys == nil {
				// More files than are opened without asking.
				var es []model.Entry
				for i := range openAtOnce + 1 {
					es = append(es, file(fmt.Sprintf("x%d", i), 1))
				}
				result(m, f, opened(t, m, 0, home+"/docs"), es...)
				for _, e := range es {
					onto(t, m, e.Name)
					press(m, "space")
				}
				press(m, "O")
			} else {
				press(m, c.keys...)
			}
			if m.pop == nil {
				t.Fatal("no popup")
			}
			es := fixture()
			es[0].Inode = 999
			result(m, f, leftView, es...)
			if m.pop != nil || !strings.Contains(screen(m), "closed, since docs/ was folded") {
				t.Fatalf("the popup stays: %T\n%s", m.pop, screen(m))
			}
			press(m, "y", "enter")
			if len(f.started) != 0 || len(f.renames) != 0 {
				t.Errorf("acted: %+v, %v", f.started, f.renames)
			}
		})
	}
	// A popup on files elsewhere stays.
	m, f := treeOf(t)
	unfoldDocs(t, m, f)
	onto(t, m, "build.sh")
	press(m, "D")
	es := fixture()
	es[0].Inode = 999
	result(m, f, leftView, es...)
	if m.pop == nil {
		t.Error("a popup on a file of the tab's directory was closed")
	}
}

// An action runs in the directory of the files it acts on, which in a
// tree may be one open under the tab's: {name} and {dir} are of the file
// acted on. With files marked in several directories it runs in the tab's,
// and one that takes {name} is refused.
func TestActionsRunInTheFilesDirectory(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	if err := os.Mkdir(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out")
	where := []string{"sh", "-c", `pwd > "$0"; printf '%s\n' "$@" >> "$0"`, out}
	m, f := loaded(t, func(s *Settings) {
		s.Dir, s.Tree = root, true
		s.Actions = []Action{
			{Key: "a", Name: "where", Run: append(slices.Clone(where), "{name}", "{dir}")},
			{Key: "b", Name: "all", Run: append(slices.Clone(where), "{dir}", "{paths}")},
		}
	})
	onto(t, m, "docs")
	press(m, "l")
	result(m, f, opened(t, m, 0, docs), docsEntries()...)
	onto(t, m, "a.txt")
	press(m, "a")
	if got, _ := os.ReadFile(out); string(got) != docs+"\na.txt\n"+docs+"\n" {
		t.Errorf("on docs/a.txt the action ran with\n%s", got)
	}
	// Marks in two directories.
	press(m, "space")
	onto(t, m, "build.sh")
	press(m, "space")
	_ = os.Remove(out)
	press(m, "a")
	if _, err := os.Stat(out); err == nil || !strings.Contains(screen(m), "{name} takes files of one directory") {
		t.Errorf("{name} on files of two directories was not refused:\n%s", screen(m))
	}
	press(m, "b")
	want := root + "\n" + root + "\n" + filepath.Join(docs, "a.txt") + "\n" + filepath.Join(root, "build.sh") + "\n"
	if got, _ := os.ReadFile(out); string(got) != want {
		t.Errorf("on two directories the action ran with\n%s\nwant\n%s", got, want)
	}
}
