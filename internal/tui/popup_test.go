package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/policy"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// screen is the screen as text, line by line.
func screen(m *Model) string { return strings.Join(plainLines(m), "\n") }

// find is the cell where text first shows on the screen.
func find(t *testing.T, m *Model, text string) (x, y int) {
	t.Helper()
	for y, l := range plainLines(m) {
		if before, _, ok := strings.Cut(l, text); ok {
			return ansi.StringWidth(before), y
		}
	}
	t.Fatalf("%q is not on the screen:\n%s", text, screen(m))
	return 0, 0
}

func click(m *Model, x, y int) {
	run(m, m.mouse(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}))
	m.mouse(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
}

// clickOn clicks the first cell of text on the screen.
func clickOn(t *testing.T, m *Model, text string) {
	t.Helper()
	x, y := find(t, m, text)
	click(m, x, y)
}

// The ? list opens over the screen, scrolls by the nav keys, and closes by
// esc alone: neither quit nor the key that opened it closes it.
func TestHelp(t *testing.T) {
	m, _ := loaded(t)
	press(m, "?")
	if m.pop == nil || !strings.Contains(screen(m), "╭ keys ─") {
		t.Fatalf("no ? list:\n%s", screen(m))
	}
	if quits(m.key(keyOf("q"))) {
		t.Error("q quits from a popup")
	}
	press(m, "?", "j", "j")
	if h, ok := m.pop.(*helpPopup); !ok || h.top != 2 {
		t.Errorf("the ? list did not scroll, or closed: %+v", m.pop)
	}
	press(m, "G")
	sp := m.pop.spec(m)
	if h, _ := m.pop.(*helpPopup); h.top+m.popupRows(sp) != len(sp.body) {
		t.Errorf("at the bottom, the first line is %d of %d", h.top, len(sp.body))
	}
	press(m, "esc")
	if m.pop != nil {
		t.Error("esc did not close it")
	}
}

// The palette narrows its list to what is typed, and runs the action
// chosen.
func TestPalette(t *testing.T) {
	m, _ := loaded(t)
	// rename from the palette opens its own popup in place of it.
	press(m, "ctrl+p", "r", "e", "n", "a", "m", "e", "enter")
	if _, ok := m.pop.(*renamePopup); !ok {
		t.Fatalf("rename from the palette opened %T", m.pop)
	}
	press(m, "esc", "esc")

	press(m, "ctrl+p", "m", "a", "r", "k")
	sp := m.pop.spec(m)
	if len(sp.list.items) == 0 || sp.list.items[0].text != "mark" || sp.list.items[0].note != "space" {
		t.Fatalf("items for mark: %+v", sp.list.items)
	}
	press(m, "enter")
	if m.pop != nil || len(m.panes[0].tab().marks) != 1 {
		t.Errorf("mark did not run: popup %v, marks %v", m.pop, m.panes[0].tab().marks)
	}

	press(m, "ctrl+p", "x", "y", "z", "z", "y")
	if !strings.Contains(screen(m), "(nothing matches)") {
		t.Errorf("no match is not said:\n%s", screen(m))
	}
	press(m, "enter")
	if m.pop == nil {
		t.Error("enter with nothing to run closed the palette")
	}
	// The first esc empties the text box, the second closes.
	press(m, "esc")
	if p, ok := m.pop.(*palettePopup); !ok || !p.text.empty() {
		t.Fatal("the first esc did not empty the text box")
	}
	press(m, "down", "down", "esc")
	if m.pop != nil {
		t.Error("the second esc did not close it")
	}
	// An action is run from it as from its key.
	press(m, "ctrl+p", "d", "r", "i", "v", "e", "s", "enter")
	if _, ok := m.pop.(*drivesPopup); !ok {
		t.Errorf("drives did not open:\n%s", screen(m))
	}
}

// rename starts from the name as shown, and renames the file by its name
// on the disk; the cursor goes with it.
func TestRename(t *testing.T) {
	m, f := loaded(t)
	press(m, "G") // がぎ.txt, decomposed on the disk
	press(m, "r")
	r, ok := m.pop.(*renamePopup)
	if !ok {
		t.Fatalf("r opened %T", m.pop)
	}
	if r.text.String() != "がぎ.txt" {
		t.Fatalf("starts from %q", r.text.String())
	}
	// Left as it was, nothing is renamed.
	press(m, "enter")
	if m.pop != nil || len(f.renames) != 0 {
		t.Fatalf("an unchanged name: popup %v, renames %v", m.pop, f.renames)
	}

	press(m, "r", "ctrl+w")
	for _, k := range []string{"n", "e", "w", ".", "t", "x", "t"} {
		press(m, k)
	}
	press(m, "enter")
	if want := [3]string{"/home/me/src/tfx", "\u304b\u3099\u304d\u3099.txt", "new.txt"}; len(f.renames) != 1 || f.renames[0] != want {
		t.Fatalf("renames = %q", f.renames)
	}
	if m.pop != nil {
		t.Fatal("the popup stays after the rename")
	}
	if !strings.Contains(screen(m), "renamed がぎ.txt to new.txt") {
		t.Errorf("the status line:\n%s", screen(m))
	}
	es := fixture()
	es[7].Name = "new.txt"
	result(m, f, leftView, es...)
	if got := cursorName(m, 0); got != "new.txt" {
		t.Errorf("the cursor is on %q", got)
	}
}

// A name that cannot be, or a rename that fails, is told in the popup,
// which stays; marks and a gone row refuse it.
func TestRenameRefused(t *testing.T) {
	m, f := loaded(t)
	press(m, "j", "j", "j", "r", "esc") // build.sh; esc empties the box
	for _, k := range []string{"a", "/", "b"} {
		press(m, k)
	}
	press(m, "enter")
	if len(f.renames) != 0 || !strings.Contains(screen(m), "a name cannot hold / or NUL") {
		t.Fatalf("a/b: renames %v\n%s", f.renames, screen(m))
	}
	press(m, "esc", "R", "E", "A", "D", "M", "E", ".", "m", "d")
	f.renameErr = fmt.Errorf("README.md: %w", policy.ErrExists)
	press(m, "enter")
	if m.pop == nil || !strings.Contains(screen(m), "README.md: already exists") {
		t.Fatalf("a rename onto a file:\n%s", screen(m))
	}
	if got := m.panes[0].tab().cursorName; got != "build.sh" {
		t.Errorf("after the failure the cursor follows %q", got)
	}
	f.renameErr = errors.ErrUnsupported
	press(m, "enter")
	if !strings.Contains(screen(m), "cannot rename without the risk") {
		t.Errorf("an unsupported volume:\n%s", screen(m))
	}
	press(m, "esc", "esc")
	if m.pop != nil {
		t.Fatal("not closed")
	}

	press(m, "space", "k", "r")
	if m.pop != nil || !strings.Contains(screen(m), "set [rename] bulk_command") {
		t.Errorf("with a mark:\n%s", screen(m))
	}
}

// The terminal's cursor stands right after the text typed in each text
// box, where an input method shows the text being composed.
func TestCursorAfterTheTypedText(t *testing.T) {
	typed := []string{"a", "あ", "b"}
	for _, tc := range []struct {
		name string
		open []string
	}{
		{"palette", []string{"ctrl+p"}},
		{"rename", []string{"j", "j", "j", "r"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := loaded(t)
			press(m, tc.open...)
			press(m, typed...)
			s, cur := m.frame()
			if cur == nil {
				t.Fatal("no cursor")
			}
			lines := strings.Split(ansi.Strip(s), "\n")
			if cur.Y < 0 || cur.Y >= len(lines) {
				t.Fatalf("cursor on row %d of %d", cur.Y, len(lines))
			}
			if left := ansi.Truncate(lines[cur.Y], cur.X, ""); !strings.HasSuffix(left, strings.Join(typed, "")) {
				t.Errorf("left of the cursor: %q", left)
			}
			if v := m.View(); v.Cursor == nil || *v.Cursor != *cur {
				t.Errorf("the view's cursor is %+v, not %+v", v.Cursor, cur)
			}
		})
	}
}

// A long name scrolls in the text box so that the cursor stays in it.
func TestLongTextKeepsTheCursorInTheBox(t *testing.T) {
	m, _ := start(t, keymap0(), 40, 24)
	press(m, "ctrl+p")
	for range 60 {
		press(m, "あ")
	}
	s, cur := m.frame()
	lines := strings.Split(ansi.Strip(s), "\n")
	if cur.X >= m.box.x+m.box.width-1 {
		t.Errorf("cursor at column %d, past the box at %d:\n%s", cur.X, m.box.x+m.box.width-1, lines[cur.Y])
	}
	if w := lipgloss.Width(strings.Split(s, "\n")[cur.Y]); w != 40 {
		t.Errorf("the line is %d cells wide", w)
	}
}

// A click on a row puts the cursor on it, and a second click soon after
// opens it; a click on the other pane gives it the keys.
func TestClickRows(t *testing.T) {
	m, f := loaded(t)
	clickOn(t, m, "README.md")
	if got := cursorName(m, 0); got != "README.md" {
		t.Fatalf("after a click: %q", got)
	}
	x, y := find(t, m, " src/ ")
	x++
	click(m, x, y)
	click(m, x, y)
	if f.last(leftView) != "/home/me/src/tfx/src" {
		t.Errorf("a double click did not open src: %q", f.last(leftView))
	}
	// Two clicks too far apart do not.
	m, f = loaded(t)
	now := clock
	m.now = func() time.Time { return now }
	x, y = find(t, m, "docs/")
	click(m, x, y)
	now = now.Add(time.Second)
	click(m, x, y)
	if len(f.opened[leftView]) != 1 {
		t.Errorf("two slow clicks opened: %v", f.opened[leftView])
	}

	x, _ = find(t, m, "│▏")
	click(m, x+5, y)
	if m.active != 1 {
		t.Error("a click on the right pane did not give it the keys")
	}
}

// The wheel scrolls the pane under the pointer, keeping the cursor on a
// row shown; the scrollbar's arrows move by a line, and its thumb follows
// the pointer while held.
func TestScrollWithTheMouse(t *testing.T) {
	m, f := start(t, keymap0(), 80, 16)
	var es []model.Entry
	for i := range 40 {
		es = append(es, file(fmt.Sprintf("file-%02d", i), 1))
	}
	result(m, f, leftView, es...)
	result(m, f, rightView, es...)
	m.render()
	_, y := find(t, m, "file-03")
	m.mouse(tea.MouseWheelMsg{X: 10, Y: y, Button: tea.MouseWheelDown})
	p := m.panes[0].tab()
	if p.top != wheelLines || p.line(p.cursor) != wheelLines {
		t.Fatalf("after the wheel: top %d, cursor on line %d", p.top, p.line(p.cursor))
	}
	// The right pane is not moved by the wheel over the left.
	if m.panes[1].tab().top != 0 {
		t.Error("the other pane scrolled")
	}

	ax, ay := find(t, m, "↓")
	click(m, ax, ay)
	if p.top != wheelLines+1 {
		t.Errorf("after ↓: top %d", p.top)
	}
	ux, uy := find(t, m, "↑")
	click(m, ux, uy)
	click(m, ux, uy)
	if p.top != wheelLines-1 {
		t.Errorf("after ↑ ↑: top %d", p.top)
	}

	// Press on the track near the top, drag to the bottom, let go.
	run(m, m.mouse(tea.MouseClickMsg{X: ux, Y: uy + 1, Button: tea.MouseLeft}))
	if p.top != 0 {
		t.Errorf("a click at the top of the track: top %d", p.top)
	}
	m.mouse(tea.MouseMotionMsg{X: ux, Y: ay - 1, Button: tea.MouseLeft})
	if room := m.listRoom(); p.top != p.lines()-room || p.line(p.cursor) < p.top || p.line(p.cursor) >= p.top+room {
		t.Errorf("dragged to the bottom: top %d, cursor on line %d", p.top, p.line(p.cursor))
	}
	m.mouse(tea.MouseReleaseMsg{X: ux, Y: ay - 1, Button: tea.MouseLeft})
	m.mouse(tea.MouseMotionMsg{X: ux, Y: uy + 1})
	if p.top == 0 {
		t.Error("the thumb follows the pointer after it was let go")
	}
}

// A popup takes the mouse: a click outside closes it and reaches nothing
// behind; an item gets the cursor by a click and runs by a second; the
// wheel scrolls it.
func TestPopupMouse(t *testing.T) {
	m, _ := loaded(t)
	press(m, "ctrl+p")
	clickOn(t, m, "mark")
	sp := m.pop.spec(m)
	if sp.list.items[*sp.list.sel].text != "mark" {
		t.Fatalf("a click did not choose mark: %q", sp.list.items[*sp.list.sel].text)
	}
	clickOn(t, m, "mark")
	if m.pop != nil || len(m.panes[0].tab().marks) != 1 {
		t.Fatalf("a second click did not run it: popup %v, marks %v", m.pop, m.panes[0].tab().marks)
	}

	press(m, "?")
	before := m.panes[0].tab().cursor
	m.mouse(tea.MouseWheelMsg{X: m.width / 2, Y: m.box.y + 3, Button: tea.MouseWheelDown})
	if h, ok := m.pop.(*helpPopup); !ok || h.top != wheelLines {
		t.Errorf("the wheel over the ? list: %+v", m.pop)
	}
	m.mouse(tea.MouseWheelMsg{X: 0, Y: 5, Button: tea.MouseWheelDown})
	if m.panes[0].tab().top != 0 {
		t.Error("the wheel reached a pane behind the popup")
	}
	click(m, 1, 5)
	if m.pop != nil {
		t.Fatal("a click outside did not close it")
	}
	if m.panes[0].tab().cursor != before {
		t.Error("the click outside reached the pane behind")
	}
}

// Every popup's lines are as wide as the terminal at any size, and the
// popup is a quarter down the screen, or centered when too high for that.
func TestPopupPlacement(t *testing.T) {
	for _, size := range [][2]int{{100, 40}, {100, 24}, {40, 12}, {20, 8}, {12, 6}} {
		for _, open := range [][]string{{"?"}, {"ctrl+p"}, {"j", "j", "j", "r"}} {
			m, _ := loaded(t)
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			press(m, open...)
			s := m.render()
			lines := strings.Split(s, "\n")
			if len(lines) != size[1] {
				t.Errorf("%v %v: %d lines", size, open, len(lines))
			}
			for i, l := range lines {
				if w := lipgloss.Width(l); w != size[0] {
					t.Errorf("%v %v: line %d is %d cells", size, open, i, w)
				}
			}
			h := len(m.box.lines)
			if m.box.y != size[1]/4 && m.box.y != max((size[1]-h)/2, 0) {
				t.Errorf("%v %v: the popup is on row %d", size, open, m.box.y)
			}
		}
	}
	// It stays where it opened as what it shows changes.
	m, _ := loaded(t)
	press(m, "ctrl+p")
	m.render()
	y := m.box.y
	press(m, "x", "y", "z")
	m.render()
	if m.box.y != y {
		t.Errorf("moved from row %d to %d", y, m.box.y)
	}
}

func TestPopupGolden(t *testing.T) {
	for _, bg := range []string{"dark", "light"} {
		t.Run(bg, func(t *testing.T) {
			m, _ := loaded(t)
			if bg == "light" {
				m.Update(tea.BackgroundColorMsg{Color: lipgloss.Color("#eff1f5")})
			}
			press(m, "ctrl+p", "r", "e")
			golden(t, "palette-"+bg, m)
			press(m, "esc", "esc", "j", "j", "j", "r", "esc", "a", "/")
			press(m, "enter")
			golden(t, "rename-"+bg, m)
			press(m, "esc", "esc", "?")
			golden(t, "help-"+bg, m)

		})
	}
}

func keymap0() keymap.Map { return keymap.Default() }

// renamedFixture is the fixture after build.sh is renamed to name.
func renamedFixture(name string) []model.Entry {
	es := fixture()
	es[3].Name = name
	return es
}

// A listing that comes while a rename is on its way, older or newer than
// the rename, leaves the cursor on the file; both panes on the directory
// follow it, under the spelling the volume gives.
func TestRenameWithListingsBetween(t *testing.T) {
	m, f := loaded(t)
	press(m, "j", "j", "j", "tab", "j", "j", "j", "tab") // build.sh in both
	press(m, "r", "ctrl+w", "z", "z", "z")
	r, _ := m.pop.(*renamePopup)
	cmd := r.spec(m).accept() // the rename is asked for, not done yet
	result(m, f, leftView, fixture()...)
	if got := cursorName(m, 0); got != "build.sh" {
		t.Fatalf("after an old listing: %q", got)
	}
	result(m, f, leftView, renamedFixture("zzz")...)
	result(m, f, rightView, renamedFixture("zzz")...)
	run(m, cmd)
	for i := range 2 {
		if r, _ := m.panes[i].tab().current(); r.Name != "zzz" || r.gone {
			t.Errorf("pane %d: the cursor is on %+v", i, r)
		}
	}
}

// A rename that fails leaves the cursor on the file it was on, whatever
// came between.
func TestFailedRenameKeepsTheCursor(t *testing.T) {
	m, f := loaded(t)
	press(m, "j", "j", "j", "r", "ctrl+w")
	for _, k := range []string{"R", "E", "A", "D", "M", "E", ".", "m", "d"} {
		press(m, k)
	}
	f.renameErr = policy.ErrExists
	r, _ := m.pop.(*renamePopup)
	cmd := r.spec(m).accept()
	result(m, f, leftView, fixture()...)
	run(m, cmd)
	if got := cursorName(m, 0); got != "build.sh" {
		t.Errorf("the cursor is on %q", got)
	}
	// A file going later is gone, not followed: the rename is over.
	press(m, "esc", "esc")
	result(m, f, leftView, renamedFixture("other")...)
	if r, _ := m.panes[0].tab().current(); !r.gone {
		t.Errorf("after the failed rename, a file that goes is followed: %+v", r)
	}
}

// A popup that grows after a resize stays on the screen.
func TestPopupGrowsAfterAResize(t *testing.T) {
	m, _ := loaded(t)
	press(m, "ctrl+p", "r", "e", "n", "a", "m", "e")
	m.render()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.render()
	press(m, "esc")
	lines := strings.Split(m.render(), "\n")
	if len(lines) != 24 {
		t.Fatalf("%d lines", len(lines))
	}
	if !strings.Contains(ansi.Strip(lines[m.box.y+len(m.box.lines)-1]), "╯") || m.box.y+len(m.box.lines) > 24 {
		t.Errorf("the popup ends on row %d", m.box.y+len(m.box.lines))
	}
}

// The text box's cursor stands after the text when what scrolls out of
// the box holds characters made of many code points.
func TestCursorAfterClusters(t *testing.T) {
	for _, s := range []string{"👨‍👩‍👧", "🇯🇵", "❤️", "か\u3099", "漢"} {
		in := newInput(strings.Repeat(s, 15))
		shown, at := in.view(20)
		if at != ansi.StringWidth(shown) || at >= 20 {
			t.Errorf("%q: cursor at %d, the text is %d cells: %q", s, at, ansi.StringWidth(shown), shown)
		}
	}
}

// Every line is as wide as the terminal with a popup open on a tiny one.
func TestTinyPopups(t *testing.T) {
	for _, size := range [][2]int{{7, 6}, {5, 5}, {30, 3}, {30, 2}, {30, 1}, {1, 1}} {
		m, _ := loaded(t)
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		press(m, "ctrl+p")
		lines := strings.Split(m.render(), "\n")
		if len(lines) != size[1] {
			t.Errorf("%v: %d lines", size, len(lines))
		}
		for i, l := range lines {
			if w := lipgloss.Width(l); w != size[0] {
				t.Errorf("%v: line %d is %d cells", size, i, w)
			}
		}
	}
}

// A cursor never moved goes with the file renamed under it too.
func TestRenameWithTheCursorNotMoved(t *testing.T) {
	m, f := loaded(t)
	press(m, "r", "ctrl+w", "z", "z", "z", "enter") // docs, where the cursor starts
	es := fixture()
	es[0].Name = "zzz"
	result(m, f, leftView, es...)
	if got := cursorName(m, 0); got != "zzz" {
		t.Errorf("the cursor is on %q", got)
	}
}

// Where the list cannot scroll, all of it showing or its end reached, the
// wheel moves the cursor a row instead.
func TestWheelMovesTheCursorWhereItCannotScroll(t *testing.T) {
	m, _ := loaded(t)
	m.render()
	_, y := find(t, m, "docs/")
	wheel := func(b tea.MouseButton) { m.mouse(tea.MouseWheelMsg{X: 10, Y: y, Button: b}) }
	wheel(tea.MouseWheelDown)
	wheel(tea.MouseWheelDown)
	if got := cursorName(m, 0); got != "bin" || m.panes[0].tab().top != 0 {
		t.Errorf("down twice over a list that fits: on %q, top %d", got, m.panes[0].tab().top)
	}
	wheel(tea.MouseWheelUp)
	wheel(tea.MouseWheelUp)
	wheel(tea.MouseWheelUp)
	if p := m.panes[0].tab(); p.cursor != -1 {
		t.Errorf("up past the first entry: row %d", p.cursor)
	}

	// At the end of a long list, the cursor goes on to the last row.
	m, f := start(t, keymap0(), 80, 16)
	var es []model.Entry
	for i := range 40 {
		es = append(es, file(fmt.Sprintf("file-%02d", i), 1))
	}
	result(m, f, leftView, es...)
	result(m, f, rightView, es...)
	m.render()
	_, y = find(t, m, "file-03")
	for range 40 {
		wheel(tea.MouseWheelDown)
	}
	if got := cursorName(m, 0); got != "file-39" {
		t.Errorf("wheeled to the end: on %q", got)
	}
}

// A popup's list that cannot scroll moves its choice with the wheel, and
// running nothing; a body to read is only scrolled.
func TestWheelMovesAPopupsChoice(t *testing.T) {
	m, _ := loaded(t)
	press(m, "ctrl+p", "p", "a")
	sp := m.pop.spec(m)
	if n := len(sp.list.items); n < 2 || n > m.popupRows(sp) {
		t.Fatalf("%d items for the test", n)
	}
	m.render()
	y := m.box.y + m.box.listAt
	m.mouse(tea.MouseWheelMsg{X: m.box.x + 4, Y: y, Button: tea.MouseWheelDown})
	if sp := m.pop.spec(m); *sp.list.sel != 1 {
		t.Errorf("the wheel down: choice %d", *sp.list.sel)
	}
	m.mouse(tea.MouseWheelMsg{X: m.box.x + 4, Y: y, Button: tea.MouseWheelUp})
	m.mouse(tea.MouseWheelMsg{X: m.box.x + 4, Y: y, Button: tea.MouseWheelUp})
	if sp := m.pop.spec(m); m.pop == nil || *sp.list.sel != 0 {
		t.Errorf("the wheel up past the first: choice %d", *sp.list.sel)
	}
}
