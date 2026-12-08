package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/tui/statusline"
)

// The mouse is always on. What is under the pointer is asked of the
// layers last drawn (frame), so that a click lands on what is drawn there.

// doubleClick is the longest time between the two clicks of a double
// click; wheelLines how many lines a turn of the wheel scrolls. They are
// constants: there is no right value that differs by person.
const (
	doubleClick = 400 * time.Millisecond
	wheelLines  = 3
)

// scroller is something that scrolls and has a scrollbar: a list of room
// rows showing total rows from first, which set moves. step is the rows
// an arrow of the scrollbar moves it by, one when unset: a list whose
// items take more rows moves by an item.
type scroller struct {
	first, room, total int
	set                func(first int)
	step               int
}

// lastClick is the last click on a row, for a double click.
type lastClick struct {
	at       time.Time
	pane     int
	row      int
	occupied bool
}

// mouse handles a mouse message.
func (m *Model) mouse(msg tea.MouseMsg) tea.Cmd {
	mo := msg.Mouse()
	switch msg.(type) {
	case tea.MouseClickMsg:
		if m.pop == nil {
			// A click takes the cursors from the entries the finder chose,
			// still to be read, as a key does.
			for _, pn := range m.panes {
				pn.tab().seek = ""
			}
		}
		switch mo.Button {
		case tea.MouseLeft:
			return m.click(mo.X, mo.Y)
		case tea.MouseMiddle:
			if id, _, _ := m.hit(mo.X, mo.Y); id == layerHeader {
				m.endSearch()
				m.headerMiddleClick(mo.X)
			}
		}
	case tea.MouseMotionMsg:
		if m.drag != nil {
			m.drag(mo.X, mo.Y)
		}
	case tea.MouseReleaseMsg:
		m.drag = nil
		if m.resized {
			m.resized = false
			return m.saveLayout()
		}
	case tea.MouseWheelMsg:
		switch mo.Button {
		case tea.MouseWheelUp:
			m.wheel(mo.X, mo.Y, -wheelLines)
		case tea.MouseWheelDown:
			m.wheel(mo.X, mo.Y, wheelLines)
		}
	}
	return nil
}

// hit is the layer under (x, y), and the point inside it.
func (m *Model) hit(x, y int) (id string, lx, ly int) {
	if m.comp == nil {
		m.frame()
	}
	if m.comp == nil {
		return "", 0, 0
	}
	h := m.comp.Hit(x, y)
	if h.Empty() {
		return "", 0, 0
	}
	b := h.Bounds()
	return h.ID(), x - b.Min.X, y - b.Min.Y
}

// click handles a left click. With a popup open, a click outside it closes
// it, as esc does, and reaches nothing behind it.
func (m *Model) click(x, y int) tea.Cmd {
	m.endSearch()
	id, lx, ly := m.hit(x, y)
	if m.pop != nil {
		if id != layerPopup {
			m.closePopup()
			return nil
		}
		return m.popupClick(lx, ly)
	}
	// With the log open, a click outside it closes it, and reaches
	// nothing behind it.
	if m.logOpen {
		if id != layerLogOpen {
			m.closeLog()
		} else if lx == m.width-2 && ly >= 1 {
			m.scrollbarClick(m.logScroller(), ly-1, y)
		}
		return nil
	}
	if m.grabBorder(x, y) {
		return nil
	}
	switch id {
	case layerViewer, layerPreview:
		// The scrollbar is the last column inside the frame.
		s, w := m.viewerScroller, m.width
		if id == layerPreview {
			_, _, pw, _ := m.previewBox()
			s, w = m.previewScroller, pw
		}
		if lx == w-2 && ly >= 1 {
			m.scrollbarClick(s(), ly-1, y)
		}
		return nil
	}
	if id == layerHeader {
		m.headerClick(x)
		return nil
	}
	// A click on the log area opens it at the record clicked; one on the
	// status line saying a failure opens it at that failure's record.
	if id == layerLog {
		m.openLog(m.logRecordAt(ly))
		return nil
	}
	if id == layerStatus {
		if kind, _ := m.line.Shown(m.now(), m.activities(), ""); kind == statusline.Failure {
			m.openLog(m.failRecord())
		}
		return nil
	}
	if id == layerJobs {
		m.jobListClick(ly)
		return nil
	}
	for i, pid := range layerPanes {
		if id == pid {
			return m.paneClick(i, lx, ly)
		}
	}
	return nil
}

// paneClick handles a click at (x, y) inside pane i: it takes the keys;
// a row gets the cursor, and a second click on it soon after opens it;
// the scrollbar scrolls.
func (m *Model) paneClick(i, x, y int) tea.Cmd {
	m.active = i
	p := m.panes[i].tab()
	room := m.listRoom()
	if y < 2 || y >= 2+room {
		return nil
	}
	w := m.leftWidth()
	if i == 1 {
		w = m.width - w
	}
	if x == w-2 {
		m.scrollbarClick(m.paneScroller(p, room), y-2, 1+y)
		return nil
	}
	at := p.top + y - 2
	if at >= p.lines() {
		return nil
	}
	// In a tree, a click on the mark of a directory opens or folds it.
	if i := p.at(at); p.tree && p.loaded && i >= 0 {
		r := p.rows()[i]
		lead, glyph := treeCells(r, columnsFor(w-3))
		if from := 1 + rowLead + lead; glyph && r.Kind == model.KindDir && !r.gone && x >= from && x < from+treeGlyph {
			m.last = lastClick{}
			m.toggleAt(p, i)
			return nil
		}
	}
	now := m.now()
	double := m.last.occupied && m.last.pane == i && m.last.row == at && now.Sub(m.last.at) <= doubleClick
	m.last = lastClick{at: now, pane: i, row: at, occupied: !double}
	if i := p.at(at); i == -1 {
		p.clickParent()
	} else {
		p.moveTo(i)
	}
	if p.line(p.cursor) != at {
		// A row not taken, such as one drawn while the directory is read.
		return nil
	}
	if double {
		return m.enter(p)
	}
	return nil
}

// paneScroller is p's list as a scroller: moving it keeps the cursor on a
// row shown.
func (m *Model) paneScroller(p *tab, room int) scroller {
	return scroller{first: p.top, room: room, total: p.lines(), set: func(first int) {
		p.top = max(0, min(first, p.lines()-room))
		if cur := p.line(p.cursor); cur < p.top || cur >= p.top+room {
			p.moveTo(p.at(max(p.top, min(cur, p.top+room-1))))
		}
	}}
}

// scrollbarClick handles a click on row r of a scrollbar, at row y of the
// screen: ↑ and ↓ move by a line; on the track the thumb's middle goes
// where it is clicked, and follows the pointer while the button is held.
func (m *Model) scrollbarClick(s scroller, r, y int) {
	if s.total <= s.room || s.room < 3 {
		return
	}
	step := max(s.step, 1)
	switch r {
	case 0:
		s.set(s.first - step)
	case s.room - 1:
		s.set(s.first + step)
	default:
		length := s.room - 2
		span := max(length-1, 1)
		at := func(t int) {
			t = max(0, min(t, length-1))
			s.set((t*(s.total-s.room) + span/2) / span)
		}
		at(r - 1)
		m.drag = func(_, to int) { at(r - 1 + to - y) }
	}
}

// wheel scrolls what is under (x, y) by d lines: the popup open, or the
// pane under the pointer.
func (m *Model) wheel(x, y, d int) {
	id, _, _ := m.hit(x, y)
	if m.logOpen {
		if id == layerLogOpen {
			s := m.logScroller()
			s.set(s.first + d)
		}
		return
	}
	if m.pop != nil {
		if id == layerPopup {
			sp := m.pop.spec(m)
			if s := m.popupScroller(sp); s.set != nil {
				// In a list whose items take more rows, the wheel moves by
				// whole items: its rows, rounded up to items.
				if step := max(s.step, 1); step > 1 {
					n := (max(d, -d) + step - 1) / step * step
					if d < 0 {
						n = -n
					}
					d = n
				}
				s.set(s.first + d)
				// A list that cannot scroll moves its choice a row, as a
				// pane does; a body to read has no choice to move.
				if l := sp.list; l != nil && s.first == *l.top*l.per() && l.size() > 0 {
					step := 1
					if d < 0 {
						step = -1
					}
					l.choose(l.near(*l.sel+step, step))
				}
			}
		}
		return
	}
	switch id {
	case layerViewer:
		m.scrollViewer(d)
		return
	case layerPreview:
		s := m.previewScroller()
		s.set(s.first + d)
		return
	}
	for i, pid := range layerPanes {
		if id == pid {
			// The wheel scrolls the list; where it cannot (all of it
			// shows, or its end is reached), it moves the cursor a row,
			// so that the wheel always does something.
			p := m.panes[i].tab()
			s := m.paneScroller(p, m.listRoom())
			before := p.top
			s.set(s.first + d)
			if p.top == before {
				if d > 0 {
					p.moveTo(p.cursor + 1)
				} else {
					p.moveTo(p.cursor - 1)
				}
			}
		}
	}
}

// popupScroller is the popup's list or body as a scroller.
func (m *Model) popupScroller(sp popupSpec) scroller {
	rows := m.popupRows(sp)
	if sp.list != nil {
		// In rows, as the scrollbar is drawn; the list moves by items.
		l := sp.list
		per := l.per()
		shown := rows / per
		return scroller{first: *l.top * per, room: rows, total: l.size() * per, step: per, set: func(first int) {
			*l.top = max(0, min(first/per, l.size()-shown))
			// The choice stays in what shows, on an item that can be
			// chosen, looked for from the edge it was kept in by.
			d := 1
			if *l.sel > *l.top+shown-1 {
				d = -1
			}
			l.choose(l.near(max(*l.top, min(*l.sel, *l.top+shown-1)), d))
		}}
	}
	if sp.bodyTop != nil {
		return scroller{first: *sp.bodyTop, room: rows, total: len(sp.body), set: func(first int) {
			*sp.bodyTop = max(0, min(first, len(sp.body)-rows))
		}}
	}
	return scroller{}
}

// popupClick handles a click at (x, y) inside the popup's box: an item of
// its list gets the cursor, and a click on the item under the cursor
// chooses it.
func (m *Model) popupClick(x, y int) tea.Cmd {
	sp := m.pop.spec(m)
	b := m.box
	r := y - b.listAt
	if r < 0 || r >= b.rows {
		return nil
	}
	if x == b.width-2 {
		m.scrollbarClick(m.popupScroller(sp), r, b.y+y)
		return nil
	}
	if sp.list == nil {
		return nil
	}
	n := *sp.list.top + r/sp.list.per()
	if n >= sp.list.size() || sp.list.at(n).head {
		return nil
	}
	if n == *sp.list.sel && sp.accept != nil {
		return sp.accept()
	}
	sp.list.choose(n)
	return nil
}
