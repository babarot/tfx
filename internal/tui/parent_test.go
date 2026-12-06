package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// The parent row is no entry: with the cursor on it and nothing marked,
// no key of the pane, and no action of the config file, makes the parent
// directory, or the pane's own, the target of a file operation. Keys
// that act on the directory shown (making one in it) or on past jobs may
// still do their work.
func TestTheParentRowIsNoTarget(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "child")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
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
	for _, k := range keys {
		t.Run(k, func(t *testing.T) {
			_ = os.Remove(out)
			m, f := start(t, keymap.Default(), 100, 24, func(s *Settings) {
				s.Dir, s.Actions = dir, actions
				s.Trash, s.Open, s.Editor = args(out, "{paths}"), args(out, "{paths}"), args(out, "{paths}")
			})
			result(m, f, leftView, fixture()...)
			result(m, f, rightView, fixture()...)
			press(m, "g")
			if p := m.panes[0].tab(); p.cursor != -1 {
				t.Fatalf("g: the cursor is on row %d", p.cursor)
			}
			// Whatever the key opens is answered yes, then closed.
			press(m, k, "y", "enter", "esc", "esc")
			bad := func(p string) bool { p = filepath.Clean(p); return p == root || p == dir }
			for _, s := range f.started {
				for _, src := range s.Sources {
					if bad(src) {
						t.Errorf("a job on %s: %+v", src, s)
					}
				}
				if filepath.Clean(s.Dest) == root {
					t.Errorf("a job into the parent: %+v", s)
				}
			}
			for _, r := range f.renames {
				t.Errorf("a rename: %v", r)
			}
			if b, err := os.ReadFile(out); err == nil {
				for l := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
					if l == "" || bad(l) || l == ".." || l == "child" {
						t.Errorf("a command was given %q", l)
					}
				}
			}
		})
	}
}

// enter and a double click on the parent row go up, with the cursor on
// the directory left; there is no parent row at the root.
func TestParentRowGoesUp(t *testing.T) {
	m, f := loaded(t)
	press(m, "g", "enter")
	if f.last(leftView) != "/home/me/src" {
		t.Fatalf("enter on the parent row opened %q", f.last(leftView))
	}
	result(m, f, leftView, dir("tfx"), dir("other"))
	if got := cursorName(m, 0); got != "tfx" {
		t.Errorf("back up, the cursor is on %q", got)
	}

	m, f = loaded(t)
	m.render()
	_, y := find(t, m, "..")
	click(m, 10, y)
	click(m, 10, y)
	if f.last(leftView) != "/home/me/src" {
		t.Errorf("a double click on the parent row opened %q", f.last(leftView))
	}

	m, f = start(t, keymap.Default(), 100, 24, func(s *Settings) { s.Dir = "/" })
	result(m, f, leftView, dir("usr"))
	if m.panes[0].tab().hasParent() || strings.Contains(screen(m), "..") {
		t.Errorf("a parent row at the root:\n%s", screen(m))
	}
	press(m, "g", "enter")
	if f.last(leftView) != "/usr" {
		t.Errorf("g enter at the root opened %q", f.last(leftView))
	}
}

// Entering a directory puts the cursor on its first entry, or on the
// parent row when there is none. Keys typed while it is read do not move
// the cursor, so that down then enter acts on what comes; only a click
// chooses the parent row then.
func TestCursorOnEntering(t *testing.T) {
	m, f := loaded(t)
	press(m, "j", "enter")
	press(m, "j")
	result(m, f, leftView, file("a", 1), file("b", 1))
	if got := cursorName(m, 0); got != "a" {
		t.Errorf("down while reading, then the listing: on %q", got)
	}
	// Nor up, the top or a page up: enter typed after them still does
	// nothing while the directory is read.
	for _, k := range []string{"k", "g", "ctrl+u"} {
		m, f := start(t, keymap.Default(), 100, 7)
		result(m, f, leftView, fixture()...)
		result(m, f, rightView, fixture()...)
		press(m, "j", "enter")
		opened := len(f.opened[leftView])
		press(m, k, "enter")
		if p := m.panes[0].tab(); p.cursor != 0 || p.touched || len(f.opened[leftView]) != opened {
			t.Errorf("%s then enter while reading: row %d, touched %v, opened %v", k, p.cursor, p.touched, f.opened[leftView][opened:])
		}
	}

	press(m, "backspace")
	result(m, f, leftView, fixture()...)
	press(m, "g", "j", "enter")
	result(m, f, leftView)
	if p := m.panes[0].tab(); p.cursor != -1 {
		t.Errorf("an empty directory: the cursor is on row %d", p.cursor)
	}
	result(m, f, leftView, file("new", 1))
	if p := m.panes[0].tab(); p.cursor != -1 {
		t.Errorf("a file came: the cursor left the parent row for %d", p.cursor)
	}

	m, f = loaded(t)
	press(m, "j", "enter")
	m.render()
	_, y := find(t, m, "..")
	click(m, 10, y)
	result(m, f, leftView, file("a", 1))
	if p := m.panes[0].tab(); p.cursor != -1 {
		t.Errorf("clicked while reading: the cursor is on row %d", p.cursor)
	}

	// A listing that empties takes an untouched cursor to the parent
	// row; a touched one stays on its file, gone, until it leaves it.
	m, f = loaded(t)
	result(m, f, leftView)
	if p := m.panes[0].tab(); p.cursor != -1 || p.cursorName != "" {
		t.Errorf("emptied: row %d, name %q", p.cursor, p.cursorName)
	}
	m, f = loaded(t)
	press(m, "j", "j")
	result(m, f, leftView)
	if r, ok := m.panes[0].tab().current(); !ok || !r.gone {
		t.Fatalf("emptied under the cursor: %+v", r)
	}
	press(m, "k")
	if p := m.panes[0].tab(); p.cursor != -1 || p.cursorName != "" || len(p.rows()) != 0 {
		t.Errorf("left the gone row: row %d, name %q, rows %d", p.cursor, p.cursorName, len(p.rows()))
	}
}

// The top of a zip has a parent row back to the zip's directory.
func TestParentRowInAZip(t *testing.T) {
	m, f := loaded(t, func(s *Settings) { s.Dir = "/d/a.zip" + model.ArchiveMark })
	_ = f
	if !m.panes[0].tab().hasParent() {
		t.Fatal("no parent row at the top of a zip")
	}
	press(m, "g", "enter")
	if f.last(leftView) != "/d" {
		t.Errorf("went up to %q", f.last(leftView))
	}
}

// drawnCursor is the name on the row the active pane draws the cursor on,
// ".." for the parent row, "" when none is drawn.
func drawnCursor(m *Model) string {
	w := m.leftWidth()
	for _, l := range plainLines(m) {
		left := []rune(l)
		if len(left) < w {
			continue
		}
		s := string(left[:w])
		if _, rest, ok := strings.Cut(s, "│▎"); ok {
			name, _, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(rest, "●")), "  ")
			name = strings.TrimSuffix(name, " (gone)")
			return strings.TrimSuffix(name, "/")
		}
	}
	return ""
}

// The row drawn as the cursor's is the row that keys act on, after every
// way of moving it: keys, pages, the wheel, the scrollbar, a click, a
// search and a gone row. A line shifted by the parent row would make an
// operation act on the file next to the one shown.
func TestTheDrawnCursorIsTheCurrentRow(t *testing.T) {
	m, f := start(t, keymap.Default(), 80, 16)
	var es []model.Entry
	for i := range 40 {
		es = append(es, file(fmt.Sprintf("file-%02d", i), 1))
	}
	result(m, f, leftView, es...)
	result(m, f, rightView, es...)
	check := func(after string) {
		t.Helper()
		m.render()
		want := ".."
		if r, ok := m.panes[0].tab().current(); ok {
			want = r.Name
		}
		if got := drawnCursor(m); got != want {
			t.Errorf("after %s: drawn on %q, current %q", after, got, want)
		}
	}
	check("start")
	for _, k := range []string{"j", "k", "g", "j", "G", "ctrl+u", "ctrl+u", "g", "ctrl+d", "ctrl+d", "k"} {
		press(m, k)
		check(k)
	}
	press(m, "g")
	m.render()
	_, y := find(t, m, "file-03")
	m.mouse(tea.MouseWheelMsg{X: 10, Y: y, Button: tea.MouseWheelDown})
	check("the wheel")
	m.mouse(tea.MouseWheelMsg{X: 10, Y: y, Button: tea.MouseWheelUp})
	check("the wheel up")
	ax, ay := find(t, m, "↓")
	click(m, ax, ay)
	check("the scrollbar's ↓")
	_, y = find(t, m, "file-05")
	click(m, 10, y)
	check("a click")
	press(m, "/", "1", "7", "enter")
	check("a search")
	press(m, "g", "/", "0", "esc")
	check("a search let go")
	press(m, "j", "j")
	result(m, f, leftView, append(es[:1:1], es[2:]...)...)
	check("a gone row")
	press(m, "k")
	check("leaving the gone row")
}
