package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/name"
)

// maxTabs is the most tabs a pane has: as many as the keys that show a tab
// by its number, so that every tab has one.
const maxTabs = 9

// The directories a new tab opens, as [tabs] new_dir names them.
const (
	NewTabCurrent = "current"
	NewTabHome    = "home"
	NewTabStart   = "start"
)

// showTab shows tab at of pane i. The tab hidden keeps its rows, cursor
// and marks, and is read no more; the one shown is read again.
func (m *Model) showTab(i, at int) {
	pn := m.panes[i]
	if at < 0 || at >= len(pn.tabs) || at == pn.at {
		return
	}
	pn.tab().hide()
	pn.at = at
	pn.tab().show(m.eng)
	m.last = lastClick{}
}

// newTab opens a tab in pane i right of the one shown, in the directory
// [tabs] new_dir names, and shows it.
func (m *Model) newTab(i int) {
	cur := m.panes[i].tab()
	dir, back := cur.path, cur.cursorName
	if cur.cursorDir != cur.path {
		back = ""
	}
	switch m.set.NewTabDir {
	case NewTabHome:
		dir, back = m.set.Home, ""
	case NewTabStart:
		dir, back = m.set.Dir, ""
	}
	if dir == "" {
		dir = cur.path
	}
	m.newTabIn(i, dir, back)
}

// newTabIn opens a tab in pane i right of the one shown, in dir with the
// cursor on back, and shows it.
func (m *Model) newTabIn(i int, dir, back string) {
	pn := m.panes[i]
	if len(pn.tabs) >= maxTabs {
		m.line.Refuse(m.now(), fmt.Sprintf("a pane has at most %d tabs", maxTabs))
		return
	}
	t := newTab(pn.view)
	m.setUp(t)
	pn.tab().hide()
	pn.tabs = slices.Insert(pn.tabs, pn.at+1, t)
	pn.at++
	t.open(m.eng, dir, back, "")
	m.last = lastClick{}
}

// closeTab closes tab at of pane i. Closing the tab shown shows the one
// left of it, or right of it when it is the first. The last tab of a pane
// is not closed.
func (m *Model) closeTab(i, at int) {
	pn := m.panes[i]
	if at < 0 || at >= len(pn.tabs) {
		return
	}
	if len(pn.tabs) == 1 {
		m.line.Refuse(m.now(), "the last tab of a pane is not closed")
		return
	}
	shown := at == pn.at
	pn.tabs[at].hide()
	pn.tabs = slices.Delete(pn.tabs, at, at+1)
	switch {
	case shown:
		pn.at = max(at-1, 0)
		pn.tab().show(m.eng)
		m.last = lastClick{}
	case at < pn.at:
		pn.at--
	}
}

// cycleTab shows the tab d away from the one shown in pane i, round from
// one end to the other.
func (m *Model) cycleTab(i, d int) {
	pn := m.panes[i]
	n := len(pn.tabs)
	m.showTab(i, ((pn.at+d)%n+n)%n)
}

// stillReading refuses an operation on p while a tab shown again is read,
// or a directory open in its tree: the rows it shows are as they were when
// it was hidden, and a file of the same name may since have taken a marked
// file's place.
func (m *Model) stillReading(p *tab) bool {
	if !p.stillReading() {
		return false
	}
	m.line.Refuse(m.now(), "still reading "+m.shownPath(p.path))
	return true
}

// tabLabel is the name a tab is shown by: its directory's, ~ for the home
// directory, the zip's at the top of a zip.
func (m *Model) tabLabel(path string) string {
	switch {
	case path == "":
		return ""
	case m.set.Home != "" && path == m.set.Home:
		return "~"
	}
	if zip, inner, ok := model.SplitArchive(path); ok {
		if inner == "" {
			return name.Display(filepath.Base(zip))
		}
		path = inner
	}
	return name.Display(filepath.Base(path))
}

// tabCellKind is what a cell of a tab bar is.
type tabCellKind int

const (
	cellTab tabCellKind = iota
	cellPlus
	// cellBefore and cellAfter tell how many tabs are hidden left and
	// right of those shown.
	cellBefore
	cellAfter
)

// tabCell is a part of pane i's tab bar on the first line: x and w are
// its place, at the tab it is, for a cellTab.
type tabCell struct {
	kind tabCellKind
	x, w int
	at   int
	text string
}

// tabCells lays out pane i's tab bar: what is drawn where. The drawing and
// the mouse both take it from here, so that a click lands on the tab drawn
// under it.
//
// Each tab is " name ", a cell apart, then [+] while the pane has room for
// another tab. When they do not all fit, the run of tabs around the one
// shown that fits is drawn, with the count of those hidden at each end.
func (m *Model) tabCells(i int) []tabCell {
	x0, room := m.tabRoom(i)
	if room <= 0 {
		return nil
	}
	pn := m.panes[i]
	labels := make([]string, len(pn.tabs))
	for k, t := range pn.tabs {
		labels[k] = m.tabLabel(t.path)
		if m.set.TabNumbers {
			labels[k] = fmt.Sprintf("%d %s", k+1, labels[k])
		}
	}
	plus := len(pn.tabs) < maxTabs
	width := func(s, e int) int {
		w := 0
		for k := s; k <= e; k++ {
			w += ansi.StringWidth(labels[k]) + 2
		}
		w += e - s
		if plus {
			w += 4 // " [+]"
		}
		if s > 0 {
			w += len(fmt.Sprint(s)) + 2 // "<n "
		}
		if after := len(labels) - 1 - e; after > 0 {
			w += len(fmt.Sprint(after)) + 2 // " n>"
		}
		return w
	}
	// The widest run around the tab shown that fits.
	s, e := pn.at, pn.at
	for grown := true; grown; {
		grown = false
		if e+1 < len(labels) && width(s, e+1) <= room {
			e, grown = e+1, true
		}
		if s > 0 && width(s-1, e) <= room {
			s, grown = s-1, true
		}
	}
	var cells []tabCell
	x, end := x0, x0+room
	add := func(c tabCell) {
		c.x, c.w = x, ansi.StringWidth(c.text)
		if x+c.w > end {
			c.text = ansi.Truncate(c.text, max(end-x, 0), "…")
			c.w = ansi.StringWidth(c.text)
		}
		if c.w > 0 {
			cells = append(cells, c)
		}
		x += c.w + 1
	}
	if s > 0 {
		add(tabCell{kind: cellBefore, at: s - 1, text: fmt.Sprintf("<%d", s)})
	}
	for k := s; k <= e; k++ {
		add(tabCell{kind: cellTab, at: k, text: " " + labels[k] + " "})
	}
	if after := len(labels) - 1 - e; after > 0 {
		add(tabCell{kind: cellAfter, at: e + 1, text: fmt.Sprintf("%d>", after)})
	}
	if plus {
		add(tabCell{kind: cellPlus, text: "[+]"})
	}
	return cells
}

// tabRoom is where pane i's tab bar goes on the first line: above the
// pane, the left one after tfx's name, a cell short of the next.
func (m *Model) tabRoom(i int) (x, w int) {
	lw := m.leftWidth()
	if i == 0 {
		x = ansi.StringWidth(headerName) + 1
		return x, lw - x - 1
	}
	return lw, m.width - lw
}

// headerName is tfx's name at the left of the first line.
const headerName = " tfx "

// header is the first line: tfx's name, then the tabs of each pane above
// it.
func (m *Model) header() string {
	var l line
	l.add(m.st.name, headerName)
	for i := range m.panes {
		for _, c := range m.tabCells(i) {
			l.pad(m.st.base, c.x)
			st := m.st.label
			if c.kind == cellTab {
				switch {
				case c.at != m.panes[i].at:
					st = m.st.chipOff
				case i == m.active:
					st = m.st.chipOn
				default:
					st = m.st.chipShown
				}
			}
			l.add(st, c.text)
		}
	}
	return l.fill(m.st.base, m.width)
}

// headerClick handles a click on the first line: a tab is shown, in a
// pane then active; [+] opens a tab; a count of hidden tabs shows the next
// one that way.
func (m *Model) headerClick(x int) {
	if m.view != nil {
		return
	}
	for i := range m.panes {
		for _, c := range m.tabCells(i) {
			if x < c.x || x >= c.x+c.w {
				continue
			}
			m.active = i
			switch c.kind {
			case cellPlus:
				m.newTab(i)
			default:
				m.showTab(i, c.at)
			}
			return
		}
	}
}

// headerMiddleClick closes the tab under x.
func (m *Model) headerMiddleClick(x int) {
	if m.view != nil || m.pop != nil {
		return
	}
	for i := range m.panes {
		for _, c := range m.tabCells(i) {
			if c.kind == cellTab && x >= c.x && x < c.x+c.w {
				m.closeTab(i, c.at)
				return
			}
		}
	}
}

// tabAction runs a tab action of the keymap on the active pane; false
// when a is none.
func (m *Model) tabAction(a string) bool {
	i := m.active
	switch a {
	case "new_tab":
		m.newTab(i)
	case "close_tab":
		m.closeTab(i, m.panes[i].at)
	case "next_tab":
		m.cycleTab(i, 1)
	case "prev_tab":
		m.cycleTab(i, -1)
	default:
		n, ok := strings.CutPrefix(a, "tab_")
		if !ok || len(n) != 1 || n[0] < '1' || n[0] > '9' {
			return false
		}
		m.showTab(i, int(n[0]-'1'))
	}
	return true
}
