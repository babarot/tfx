package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// showing is the path of the tab pane i shows, and how many tabs it has.
func showing(m *Model, i int) (string, int) { return m.panes[i].tab().path, len(m.panes[i].tabs) }

// A copy or a move goes to the tab the other pane shows, never to one it
// hides; and a tab shown again is no destination until it is read.
func TestTabDestination(t *testing.T) {
	m, f := loaded(t)
	// The right pane: a second tab, in docs.
	press(m, "tab", "t")
	result(m, f, rightView, fixture()...)
	press(m, "g", "j", "enter")
	result(m, f, rightView, file("guide.md", 1))
	if p, n := showing(m, 1); p != "/home/me/src/tfx/docs" || n != 2 {
		t.Fatalf("right pane: %s, %d tabs", p, n)
	}
	press(m, "tab", "c")
	if len(f.started) != 1 || f.started[0].Dest != "/home/me/src/tfx/docs" {
		t.Fatalf("copied into %+v", f.started)
	}
	// The right pane shows its first tab again: until it is read, it is
	// no destination.
	press(m, "tab", "1", "tab", "c")
	if len(f.started) != 1 {
		t.Errorf("copied into a tab still being read: %+v", f.started[1:])
	}
	if !strings.Contains(screen(m), "still reading") {
		t.Errorf("no word of why:\n%s", screen(m))
	}
	result(m, f, rightView, fixture()...)
	press(m, "c")
	if len(f.started) != 2 || f.started[1].Dest != "/home/me/src/tfx" {
		t.Errorf("copied into %+v", f.started[1:])
	}
}

// What an operation acts on is in the tab shown: marks in a hidden tab
// are no targets, and each tab keeps its own.
func TestHiddenMarksAreNoTargets(t *testing.T) {
	m, f := loaded(t)
	press(m, "j", "j", "space") // marks bin
	press(m, "t")
	result(m, f, leftView, fixture()...)
	press(m, "c")
	if len(f.started) != 1 || len(f.started[0].Sources) != 1 || filepath.Base(f.started[0].Sources[0]) == "bin" {
		t.Fatalf("copied %+v", f.started)
	}
	press(m, "1")
	result(m, f, leftView, fixture()...)
	if !hasMark(m.panes[0].tab(), "bin") {
		t.Error("the first tab lost its mark")
	}
}

// A result of a tab no longer shown is not drawn into the one shown.
func TestAStaleReadIsNotDrawn(t *testing.T) {
	m, f := loaded(t)
	press(m, "t")
	old := f.gens[leftView]
	press(m, "1")
	m.Update(eventMsg{View: leftView, Gen: old, Listing: model.Listing{Path: "/home/me/src/tfx", Entries: []model.Entry{file("stale", 1)}}})
	if p := m.panes[0].tab(); p.index("stale") >= 0 || !p.reshown {
		t.Errorf("the first tab took the second's read: %v", p.list)
	}
	if p := m.panes[0].tabs[1]; p.loaded {
		t.Error("a hidden tab took a read")
	}
}

// A tab shown again keeps its rows, cursor and marks until it is read;
// the names sent first do not replace them; then what came while it was
// hidden stands out, and the cursor stays on its file, moved or not.
func TestATabShownAgain(t *testing.T) {
	for _, moved := range []bool{true, false} {
		m, f := loaded(t)
		want := "docs"
		if moved {
			press(m, "j", "j", "j", "space") // marks build.sh, then down
			want = "photo.heic"
		}
		press(m, "t")
		result(m, f, leftView, fixture()...)
		press(m, "1")
		p := m.panes[0].tab()
		if cursorName(m, 0) != want {
			t.Fatalf("moved %v: shown again, the cursor is on %q", moved, cursorName(m, 0))
		}
		es := append([]model.Entry{dir("aaa")}, fixture()...)
		partial(m, f, leftView, es...)
		if p.index("aaa") >= 0 || p.partial || len(p.fresh) != 0 {
			t.Errorf("moved %v: the names alone replaced the rows: %v", moved, p.list)
		}
		result(m, f, leftView, es...)
		if !p.isFresh("aaa", clock) || len(p.fresh) != 1 {
			t.Errorf("moved %v: standing out: %v", moved, p.fresh)
		}
		if got := cursorName(m, 0); got != want {
			t.Errorf("moved %v: the cursor went from %s to %s", moved, want, got)
		}
		if moved && !hasMark(p, "build.sh") {
			t.Errorf("the marks were lost: %v", p.marks)
		}
	}
}

// While a tab shown again is read, nothing acts on its files: not a key
// of the pane, not an action of the config file.
func TestNothingActsOnATabBeingRead(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	actions := []Action{
		{Key: "a", Name: "one", Run: args(out, "{path}")},
		{Key: "b", Name: "other", Run: args(out, "{other}")},
	}
	keys := []string{"a", "b"}
	for _, a := range keymap.Default().Actions(keymap.ScopePane) {
		if _, number := tabNumber(a); number {
			continue
		}
		switch a {
		// These act on the pane or on the directory shown, not on its
		// files: making a directory in it is not refused.
		case "new_tab", "close_tab", "next_tab", "prev_tab", "switch_pane", "mkdir":
			continue
		}
		if ks := keymap.Default().Keys(a); len(ks) > 0 {
			keys = append(keys, ks[0])
		}
	}
	for _, k := range keys {
		t.Run(k, func(t *testing.T) {
			_ = os.Remove(out)
			m, f := start(t, keymap.Default(), 100, 24, func(s *Settings) {
				s.Actions = actions
				s.Trash, s.Open, s.Editor = args(out, "{paths}"), args(out, "{paths}"), args(out, "{paths}")
			})
			result(m, f, leftView, fixture()...)
			result(m, f, rightView, fixture()...)
			press(m, "t")
			result(m, f, leftView, fixture()...)
			press(m, "j", "j", "j", "1")
			press(m, k, "y", "enter", "esc", "esc")
			if len(f.started) > 0 || len(f.renames) > 0 {
				t.Errorf("acted on a tab being read: jobs %+v, renames %v", f.started, f.renames)
			}
			if b, err := os.ReadFile(out); err == nil && len(b) > 0 && k != "b" {
				t.Errorf("a command ran: %q", b)
			}
		})
	}
	// Nor an action into the other pane's tab being read.
	_ = os.Remove(out)
	m, f := start(t, keymap.Default(), 100, 24, func(s *Settings) { s.Actions = actions })
	result(m, f, leftView, fixture()...)
	result(m, f, rightView, fixture()...)
	press(m, "tab", "t")
	result(m, f, rightView, fixture()...)
	press(m, "1", "tab", "b")
	if b, err := os.ReadFile(out); err == nil && len(b) > 0 {
		t.Errorf("{other} ran into a tab being read: %q", b)
	}
}

// A tab hidden before it was read is opened again when shown, with where
// to go back to if it cannot be.
func TestATabNeverReadOpensAgain(t *testing.T) {
	m, f := loaded(t)
	press(m, "t")
	result(m, f, leftView, fixture()...)
	press(m, "g", "j", "enter") // docs, not read yet
	press(m, "1")
	result(m, f, leftView, fixture()...)
	press(m, "2")
	if f.last(leftView) != "/home/me/src/tfx/docs" || m.panes[0].tab().loaded {
		t.Fatalf("shown again: opened %q", f.last(leftView))
	}
	failure(m, f, leftView, os.ErrPermission)
	if f.last(leftView) != "/home/me/src/tfx" {
		t.Errorf("could not be opened: went to %q", f.last(leftView))
	}
}

// A pane has one to nine tabs: [+] goes at nine, and the last tab is not
// closed.
func TestTabLimits(t *testing.T) {
	m, f := loaded(t)
	for range 8 {
		press(m, "t")
		result(m, f, leftView, fixture()...)
	}
	press(m, "t")
	if _, n := showing(m, 0); n != 9 {
		t.Fatalf("%d tabs", n)
	}
	if !strings.Contains(screen(m), "at most 9 tabs") {
		t.Errorf("no word of the limit:\n%s", screen(m))
	}
	for _, c := range m.tabCells(0) {
		if c.kind == cellPlus {
			t.Error("[+] at nine tabs")
		}
	}
	for range 9 {
		press(m, "x")
	}
	if _, n := showing(m, 0); n != 1 {
		t.Errorf("%d tabs left", n)
	}
	if !strings.Contains(screen(m), "last tab") {
		t.Errorf("no word of the last tab:\n%s", screen(m))
	}
}

// A new tab opens the directory [tabs] new_dir says, right of the one
// shown; "current" keeps the cursor's file.
func TestNewTabDir(t *testing.T) {
	for _, c := range []struct{ dir, want, cursor string }{
		{NewTabCurrent, "/home/me/src/tfx", "build.sh"},
		{NewTabHome, "/home/me", ""},
		{NewTabStart, "/home/me/src/tfx", "docs"},
	} {
		m, f := loaded(t, func(s *Settings) { s.NewTabDir = c.dir })
		press(m, "j", "j", "j", "1") // on build.sh, the first tab
		press(m, "t")
		if f.last(leftView) != c.want || m.panes[0].at != 1 {
			t.Errorf("%s: opened %q as tab %d", c.dir, f.last(leftView), m.panes[0].at+1)
		}
		if c.cursor == "" {
			continue
		}
		result(m, f, leftView, fixture()...)
		if got := cursorName(m, 0); got != c.cursor {
			t.Errorf("%s: the cursor is on %q", c.dir, got)
		}
	}
}

// Closing the tab shown shows the one left of it; a hidden one closed with
// the middle button leaves the tab shown as it is.
func TestClosingATab(t *testing.T) {
	m, f := loaded(t)
	for range 2 {
		press(m, "t")
		result(m, f, leftView, fixture()...)
	}
	press(m, "x")
	if m.panes[0].at != 1 {
		t.Errorf("after closing the third, tab %d", m.panes[0].at+1)
	}
	result(m, f, leftView, fixture()...)
	m.render()
	var first tabCell
	for _, c := range m.tabCells(0) {
		if c.kind == cellTab && c.at == 0 {
			first = c
		}
	}
	opened := len(f.opened[leftView])
	m.mouse(tea.MouseClickMsg{X: first.x, Y: 0, Button: tea.MouseMiddle})
	if p := m.panes[0]; len(p.tabs) != 1 || p.at != 0 || len(f.opened[leftView]) != opened {
		t.Errorf("the middle button on a hidden tab: %d tabs, at %d, opened %v", len(p.tabs), p.at, f.opened[leftView][opened:])
	}
}

// The tab keys: a number shows that tab of the active pane, and next and
// previous go round.
func TestTabKeys(t *testing.T) {
	m, f := loaded(t)
	for range 2 {
		press(m, "t")
		result(m, f, leftView, fixture()...)
	}
	for _, c := range []struct {
		key string
		at  int
	}{{"1", 0}, {"[", 2}, {"]", 0}, {"]", 1}, {"3", 2}, {"9", 2}} {
		press(m, c.key)
		if m.panes[0].at != c.at {
			t.Errorf("%s: tab %d, want %d", c.key, m.panes[0].at+1, c.at+1)
		}
	}
	if len(m.panes[1].tabs) != 1 {
		t.Error("the keys reached the other pane")
	}
}

// Where a tab is drawn is where a click shows it, at any width, with any
// number of tabs, whichever is shown; and the first line is as wide as the
// terminal.
func TestTabBarClicks(t *testing.T) {
	for _, w := range []int{30, 60, 100, 160} {
		for n := 1; n <= maxTabs; n++ {
			for at := range n {
				m, _ := start(t, keymap.Default(), w, 20)
				for i := range m.panes {
					pn := m.panes[i]
					pn.tabs = nil
					for k := range n {
						tb := newTab(pn.view)
						tb.path = fmt.Sprintf("/d/%s-%d", strings.Repeat("name", k%3+1), k)
						tb.loaded = true
						pn.tabs = append(pn.tabs, tb)
					}
					pn.at = at
				}
				if lw := ansi.StringWidth(m.header()); lw != w {
					t.Fatalf("width %d: the first line is %d wide", w, lw)
				}
				for i := range m.panes {
					for j := 0; j < len(m.tabCells(i)); j++ {
						c := m.tabCells(i)[j]
						if c.kind != cellTab {
							continue
						}
						m.render()
						if got := string([]rune(plainLines(m)[0])[c.x : c.x+c.w]); got != c.text {
							t.Fatalf("width %d: tab %d is drawn as %q, laid out as %q", w, c.at+1, got, c.text)
						}
						click(m, c.x+c.w-1, 0)
						if m.active != i || m.panes[i].at != c.at {
							t.Fatalf("width %d, %d tabs, at %d: a click on tab %d of pane %d showed tab %d of pane %d", w, n, at, c.at+1, i, m.panes[i].at+1, m.active)
						}
					}
				}
			}
		}
	}
}

// A tab hidden forgets the files it was renaming: it gets no listing to
// find them by.
func TestHidingForgetsRenames(t *testing.T) {
	m, f := loaded(t)
	p := m.panes[0].tab()
	p.renaming[1] = true
	press(m, "t")
	result(m, f, leftView, fixture()...)
	if len(p.renaming) != 0 {
		t.Errorf("a hidden tab still renames %v", p.renaming)
	}
}

// Without numbers a tab is its name alone; the tab keys follow [keys].
func TestTabsWithoutNumbersAndOtherKeys(t *testing.T) {
	km, ps := keymap.Apply(keymap.Default(), map[string][]string{"new_tab": {"T"}, "tab_1": {"f1"}})
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	m, f := start(t, km, 100, 24, func(s *Settings) { s.TabNumbers = false })
	result(m, f, leftView, fixture()...)
	result(m, f, rightView, fixture()...)
	press(m, "T")
	result(m, f, leftView, fixture()...)
	if _, n := showing(m, 0); n != 2 {
		t.Fatalf("T opened no tab: %d", n)
	}
	if l := plainLines(m)[0]; strings.Contains(l, "1 tfx") || !strings.Contains(l, " tfx ") {
		t.Errorf("first line: %q", l)
	}
	press(m, "f1")
	if m.panes[0].at != 0 {
		t.Errorf("f1 showed tab %d", m.panes[0].at+1)
	}
}

// A new tab, as the first, hides the files this run is writing.
func TestANewTabHidesThisRunsFiles(t *testing.T) {
	m, f := loaded(t, func(s *Settings) { s.Run = "abcd" })
	press(m, "t")
	result(m, f, leftView, append(fixture(), file(".tfx-tmp-abcd-1", 1), file(".tfx-tmp-other-1", 1))...)
	p := m.panes[0].tab()
	if p.index(".tfx-tmp-abcd-1") >= 0 || p.index(".tfx-tmp-other-1") < 0 {
		t.Errorf("rows: %v", p.list)
	}
}

// The first line with more tabs than fit, numbers on and off.
func TestTabBarGolden(t *testing.T) {
	for _, numbers := range []bool{true, false} {
		m, f := start(t, keymap.Default(), 80, 12, func(s *Settings) { s.TabNumbers = numbers })
		result(m, f, leftView, fixture()...)
		result(m, f, rightView, fixture()...)
		for _, d := range []string{"docs", "src", "docs", "src", "docs", "src"} {
			press(m, "t")
			result(m, f, leftView, fixture()...)
			m.panes[0].tab().path = "/home/me/src/tfx/" + d
		}
		press(m, "3")
		result(m, f, leftView, fixture()...)
		name := "tabs-overflow"
		if !numbers {
			name += "-plain"
		}
		golden(t, name, m)
	}
}
