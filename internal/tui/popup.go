package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/tui/keymap"
)

// A popup is drawn over the screen and takes every key while it is open;
// one is open at a time. It declares the parts it holds (a text box, a
// list to choose from, a body to read) in a popupSpec, and the layer here
// reads their keys and mouse input the same way in every popup: a popup
// reads no key itself.

// popup is a popup's state. spec declares it as it is now; it is built
// again for each key and each draw, and building it changes nothing.
type popup interface {
	spec(m *Model) popupSpec
}

// popupSpec is what the layer reads of the popup open.
type popupSpec struct {
	title string
	// wide asks for the wide width; the narrow one otherwise.
	wide bool
	// text is the text box, which has the focus while the popup is open.
	// aside is a few words drawn right of it, such as how many items are
	// listed; edited, when set, is told each time what is typed changes.
	text   *input
	aside  string
	edited func() tea.Cmd
	// note is a line under the text box: why what is typed cannot be
	// taken, or what is being done with it. failed draws it as a failure.
	note   string
	failed bool
	// list is the list to choose from. fixed keeps it at the most rows it
	// may show, so that the popup does not grow as items come; empty is
	// what it says with no item, "(nothing matches)" when unset.
	list  *popupList
	fixed bool
	empty string
	// body is the text to read, as lines, scrolled from *bodyTop.
	body    []string
	bodyTop *int
	// accept takes what is typed, or the item chosen, on accept (with a
	// text box) or choose (with a list only). acceptWords say what it
	// does, for the foot of the box.
	accept      func() tea.Cmd
	acceptWords string
	// keys are the actions the popup reads besides those of its parts,
	// such as yes to a question. A mouse click runs none of them: those
	// that cannot be undone are kept from a stray click.
	keys []popupKey
}

// popupKey is an action a popup reads, the words its foot shows for it,
// and what it does.
type popupKey struct {
	action keymap.Action
	words  string
	run    func() tea.Cmd
}

// popupList is a list of items with a cursor at *sel and its first item
// shown at *top. Each item takes height rows, one when unset. A long list
// gives its items by count and item instead of items, so that only those
// drawn are made.
type popupList struct {
	items    []listItem
	count    int
	item     func(i int) listItem
	sel, top *int
	height   int
	// moved, when set, is told each time the keys or the mouse move the
	// cursor.
	moved func()
}

// choose puts the cursor on item n, as the keys or the mouse ask, and
// tells the list when it moved.
func (l *popupList) choose(n int) {
	if n != *l.sel && l.moved != nil {
		l.moved()
	}
	*l.sel = n
}

// size is how many items the list has.
func (l *popupList) size() int {
	if l.item != nil {
		return l.count
	}
	return len(l.items)
}

// at is item i of the list.
func (l *popupList) at(i int) listItem {
	if l.item != nil {
		return l.item(i)
	}
	return l.items[i]
}

// per is how many rows an item of the list takes.
func (l *popupList) per() int { return max(l.height, 1) }

// near is the item nearest n that can be chosen, looked for from n in the
// direction of d first, then the other way: a heading is passed over. It
// is n, kept in the list, when there is none.
func (l *popupList) near(n, d int) int {
	n = max(0, min(n, l.size()-1))
	step := 1
	if d < 0 {
		step = -1
	}
	for _, s := range []int{step, -step} {
		for i := n; i >= 0 && i < l.size(); i += s {
			if !l.at(i).head {
				return i
			}
		}
	}
	return n
}

// listItem is an item of a list: its words, and a note at the right such
// as its key.
type listItem struct {
	text, note string
	// draw, when set, draws the item in place of text and note: its rows,
	// as many as the list's height, w cells wide, on the colors of the
	// cursor's row when sel.
	draw func(w int, sel bool) []line
	// head makes the item a heading of those under it: its text is drawn
	// as a label, and it is never chosen. Only in a list of one row items.
	head bool
}

// The widths of popups, narrow and wide, and the room kept around one on
// a small screen. They are constants: what fits is not a matter of taste.
const (
	popupNarrow = 52
	popupWide   = 76
	popupMargin = 2
	// popupMaxRows is the most rows of a list or a body a popup shows.
	popupMaxRows = 16
)

// openPopup opens p, placed when it is drawn.
// The log open is closed: one is open at a time.
func (m *Model) openPopup(p popup) {
	m.closeLog()
	m.pop = p
	m.popTop = -1
}

func (m *Model) closePopup() {
	if c, ok := m.pop.(*conflictPopup); ok {
		c.hide(m)
	}
	if f, ok := m.pop.(*finderPopup); ok {
		m.eng.StopFind(f.gen)
	}
	m.pop = nil
	m.popTop = -1
}

// popupKey gives a key to the popup open. esc steps back one level:
// it empties the text box, then closes the popup. quit, and the key that
// opened the popup, do not close it.
func (m *Model) popupKey(msg tea.KeyPressMsg) tea.Cmd {
	sp := m.pop.spec(m)
	k := msg.String()
	before := ""
	if sp.text != nil {
		before = sp.text.String()
	}
	switch {
	case k == keymap.Back:
		if sp.text != nil && !sp.text.empty() {
			sp.text.clear()
			return sp.textEdited(before)
		}
		m.closePopup()
		return nil
	case sp.text != nil && m.km.Matches("accept", k), sp.text == nil && sp.list != nil && m.km.Matches("choose", k):
		if sp.accept != nil {
			return sp.accept()
		}
		return nil
	case sp.text != nil && sp.text.edit(m.km, msg):
		return sp.textEdited(before)
	}
	for _, pk := range sp.keys {
		if m.km.Matches(pk.action, k) {
			return pk.run()
		}
	}
	// The nav keys move the list or scroll the body; with a text box,
	// only those that type nothing reach here.
	page := m.popupRows(sp) - 1
	if sp.list != nil {
		page = m.popupRows(sp)/sp.list.per() - 1 // in items
	}
	for _, d := range []struct {
		action keymap.Action
		by     int
	}{{"up", -1}, {"down", 1}, {"page_up", -max(page, 1)}, {"page_down", max(page, 1)}, {"top", -1 << 30}, {"bottom", 1 << 30}} {
		if m.km.Matches(d.action, k) {
			m.popupMove(sp, d.by)
			return nil
		}
	}
	return nil
}

// textEdited tells the popup that what is typed changed from before, when
// it did and the popup wants to know.
func (sp popupSpec) textEdited(before string) tea.Cmd {
	if sp.edited == nil || sp.text == nil || sp.text.String() == before {
		return nil
	}
	return sp.edited()
}

// popupMove moves the list's cursor, or scrolls the body, by d.
func (m *Model) popupMove(sp popupSpec, d int) {
	switch {
	case sp.list != nil:
		sp.list.choose(sp.list.near(*sp.list.sel+d, d))
	case sp.bodyTop != nil:
		*sp.bodyTop = max(0, min(*sp.bodyTop+d, len(sp.body)-m.popupRows(sp)))
	}
}

// popupRows is how many rows of its list or body the popup shows.
func (m *Model) popupRows(sp popupSpec) int {
	n, per := len(sp.body), 1
	if sp.list != nil {
		per = sp.list.per()
		n = sp.list.size() * per
		if sp.fixed {
			n = popupMaxRows
		}
	}
	room := m.height - 2*popupMargin - 2 - m.popupHead(sp) - popupFootRows
	// Whole items only: the rows of an item are not split.
	return max(min(n, popupMaxRows, room)/per*per, per)
}

// popupFootRows are the rows under the list or body: a blank one and the
// keys.
const popupFootRows = 2

// popupHead is how many rows the popup has above its list or body: the
// text box and its note.
func (m *Model) popupHead(sp popupSpec) int {
	n := 0
	if sp.text != nil {
		n++
	}
	if sp.note != "" {
		n++
	}
	return n
}

// popupBox is a popup drawn: its lines, where it stands, and where its
// parts are in it, for the mouse and the cursor.
type popupBox struct {
	lines []string
	x, y  int
	width int
	// listAt is the row the list or the body starts on, inside the box;
	// rows how many it shows.
	listAt, rows int
	// cursor is where the text box's cursor is, on the screen; nil when
	// there is no text box.
	cursor *tea.Cursor
}

// drawPopup draws the popup open and places it: a quarter down the
// screen, or centered when it is too high for that. The row is kept while
// the popup is open, so that it does not move as its content grows, and
// decided again on a resize.
func (m *Model) drawPopup() popupBox {
	sp := m.pop.spec(m)
	w := popupNarrow
	if sp.wide {
		w = popupWide
	}
	w = max(min(w, m.width-2*popupMargin), 8)
	inner := w - 2
	rows := m.popupRows(sp)

	var lines []string
	var top line
	top.add(m.st.focus, "╭")
	title := " " + sp.title + " "
	top.add(m.st.popTitle, title)
	top.add(m.st.focus, strings.Repeat("─", max(inner-ansi.StringWidth(title), 0))+"╮")
	lines = append(lines, top.fill(m.st.pop, w))

	box := popupBox{}
	row := func(body line) string {
		var l line
		l.add(m.st.focus, "│")
		l.addLine(body.cut(inner))
		l.pad(m.st.pop, inner+1)
		l.add(m.st.focus, "│")
		return l.fill(m.st.pop, w)
	}
	if sp.text != nil {
		var l line
		l.add(m.st.popPrompt, " > ")
		asideW := 0
		if sp.aside != "" {
			asideW = ansi.StringWidth(sp.aside) + 2
		}
		s, at := sp.text.view(max(inner-4-asideW, 1))
		l.add(m.st.popText, s)
		if sp.aside != "" {
			l.pad(m.st.pop, max(inner-asideW, l.w))
			l.add(m.st.popNote, sp.aside+" ")
		}
		box.cursor = tea.NewCursor(1+3+at, len(lines))
		lines = append(lines, row(l))
	}
	if sp.note != "" {
		var l line
		st := m.st.popNote
		if sp.failed {
			st = m.st.failure.Background(m.st.pop.GetBackground())
		}
		l.add(st, "   "+sp.note)
		lines = append(lines, row(l))
	}
	box.listAt, box.rows = len(lines), rows
	switch {
	case sp.list != nil:
		list := sp.list
		size := list.size()
		per := list.per()
		shown := rows / per
		sel, first := *list.sel, *list.top
		first = max(0, min(first, size-shown))
		// The heading over the item chosen shows with it.
		if sel > 0 && sel-1 < size && list.at(sel-1).head {
			first = min(first, sel-1)
		} else {
			first = min(first, sel)
		}
		if sel >= first+shown {
			first = sel - shown + 1
		}
		*sp.list.top = first
		for i := range rows {
			var l line
			n := first + i/per
			var it listItem
			if n < size {
				it = list.at(n)
			}
			if n < size && it.head {
				l.add(m.st.popNote, " "+it.text)
			} else if n < size && it.draw != nil {
				l.addLine(it.draw(inner-1, n == sel)[i%per])
			} else if n < size {
				st, nt := m.st.popText, m.st.popNote
				if n == sel {
					st, nt = m.st.popSel, m.st.popSelNote
				}
				noteW := ansi.StringWidth(it.note)
				l.add(st, " "+fit(it.text, max(inner-noteW-4, 1))+" ")
				l.add(nt, rjust(it.note, noteW)+" ")
				l.pad(st, inner-1)
			} else if n == 0 {
				empty := sp.empty
				if empty == "" {
					empty = "(nothing matches)"
				}
				l.add(m.st.popNote, "   "+empty)
			}
			l.pad(m.st.pop, inner-1)
			l.addLine(m.scrollCellOn(m.st.pop, i, rows, first*per, size*per))
			lines = append(lines, row(l))
		}
	case sp.bodyTop != nil:
		first := max(0, min(*sp.bodyTop, len(sp.body)-rows))
		*sp.bodyTop = first
		for i := range rows {
			var l line
			if first+i < len(sp.body) {
				l.add(m.st.popText, " "+sp.body[first+i])
			}
			l = l.cut(inner - 1)
			l.pad(m.st.pop, inner-1)
			l.addLine(m.scrollCellOn(m.st.pop, i, rows, first, len(sp.body)))
			lines = append(lines, row(l))
		}
	}
	// The keys, inside the frame under a blank line, as the last thing
	// read (gh-desk's foot): on the bottom edge they read as part of the
	// frame, and were dropped where they did not fit.
	lines = append(lines, row(line{}))
	var foot line
	foot.add(m.st.popNote, ansi.Truncate(m.popupFoot(sp), inner, "…"))
	lines = append(lines, row(foot))
	var bottom line
	bottom.add(m.st.focus, "╰"+strings.Repeat("─", max(inner, 0))+"╯")
	lines = append(lines, bottom.fill(m.st.pop, w))

	h := len(lines)
	if m.popTop < 0 {
		m.popTop = m.height / 4
		if m.popTop+h > m.height-1 {
			m.popTop = max((m.height-h)/2, 0)
		}
	}
	// What it shows can grow after it is placed: it moves up then, never
	// past the bottom of the screen.
	if m.popTop+h > m.height {
		m.popTop = max(m.height-h, 0)
	}
	box.lines, box.width = lines, w
	box.x, box.y = max((m.width-w)/2, 0), m.popTop
	if box.cursor != nil {
		box.cursor.X += box.x
		box.cursor.Y += box.y
	}
	return box
}

// popupFoot is the keys of the popup, for the last line inside its box.
func (m *Model) popupFoot(sp popupSpec) string {
	var hs []string
	accept := keymap.Action("choose")
	if sp.text != nil {
		accept = "accept"
	}
	if keys := m.km.Keys(accept); len(keys) > 0 && sp.accept != nil && sp.acceptWords != "" {
		hs = append(hs, keys[0]+" "+sp.acceptWords)
	}
	for _, pk := range sp.keys {
		if keys := m.km.Keys(pk.action); len(keys) > 0 {
			hs = append(hs, keys[0]+" "+pk.words)
		}
	}
	back := "close"
	if sp.text != nil && !sp.text.empty() {
		back = "clear"
	}
	hs = append(hs, keymap.Back+" "+back)
	return " " + strings.Join(hs, " · ") + " "
}
