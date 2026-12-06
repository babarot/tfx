package tui

import (
	"context"
	"fmt"
	"image"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/command"
	"github.com/babarot/tfx/internal/name"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// The viewer shows a whole file over the panes, to read it: text
// highlighted (plain past highlightMax), a hex dump of a binary file, an
// image as large as the screen lets it. The nav keys scroll it; esc and
// quit close it. Keys of the viewer's own (ScopeViewer) search it, wrap
// its lines or scroll them sideways, show its line numbers, go to a line,
// and open the editor at the line shown. What is typed for a search or a
// line is typed in a popup, so that a question of a job waits for it.

// highlightMax is the most text the viewer highlights; a longer text is
// shown plain.
const highlightMax = 256 << 10

// sideStep is how many cells a key scrolls the lines sideways.
const sideStep = 8

// viewState is the viewer open: the file, what is read of it, and the
// first row shown. ctx is done when it closes; rereading says the text is
// being highlighted again for another theme; refresh says the file is to
// be read again, as the editor may have changed it.
type viewState struct {
	path, title string
	size        int64
	// sizeLater says the file was opened from a row whose size was still
	// being read: it is read again when the row has it.
	sizeLater bool
	// gen numbers the reads of the file; only the latest is shown.
	gen       uint64
	ctx       context.Context
	cancel    context.CancelFunc
	cur       *shown
	rereading bool
	refresh   bool
	// top is the first row shown: a line, or a part of one when the lines
	// are wrapped. left is the first cell shown of each line when they are
	// not wrapped.
	top, left int
	slot      imageSlot
	// text is the layout of cur's lines, made when it is needed.
	text *viewText
	// query is what the last search looked for; hit says the viewer stands
	// on a match, the hitK-th of line hitLine.
	query         string
	hit           bool
	hitLine, hitK int
}

// openViewer opens the viewer on the file at path.
func (m *Model) openViewer(path string, size int64, sizeLater bool) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.view = &viewState{path: path, title: name.Display(filepath.Base(path)), size: size, sizeLater: sizeLater, ctx: ctx, cancel: cancel}
	return m.peek(ctx, path, size, viewerHead, 0, true)
}

// viewerKey takes a key while the viewer is open.
func (m *Model) viewerKey(k string) tea.Cmd {
	if k == keymap.Back || m.km.Matches("quit", k) {
		return m.closeViewer()
	}
	for _, a := range []keymap.Action{"help", "palette"} {
		if m.km.Matches(a, k) {
			return m.do(a)
		}
	}
	for _, a := range m.km.Actions(keymap.ScopeViewer) {
		if m.km.Matches(a, k) {
			return m.viewerDo(a)
		}
	}
	room := m.viewerRoom()
	page := max(room-1, 1)
	for _, d := range []struct {
		action keymap.Action
		by     int
	}{{"up", -1}, {"down", 1}, {"page_up", -page}, {"page_down", page}, {"top", -1 << 30}, {"bottom", 1 << 30}} {
		if m.km.Matches(d.action, k) {
			m.scrollViewer(d.by)
			return nil
		}
	}
	return nil
}

// viewerDo runs an action of the viewer, from a key or the palette.
func (m *Model) viewerDo(a keymap.Action) tea.Cmd {
	v := m.view
	if v == nil {
		return nil
	}
	switch a {
	case "find":
		if m.viewerText(a) != nil {
			m.openPopup(&findPopup{text: newInput("")})
		}
	case "find_next":
		m.findStep(a, 1)
	case "find_prev":
		m.findStep(a, -1)
	case "goto_line":
		if t := m.viewerText(a); t != nil {
			m.openPopup(&gotoPopup{text: newInput("")})
		}
	case "toggle_wrap":
		m.relayout(func() {
			m.wrap = !m.wrap
			v.left = 0
		})
		if m.wrap {
			m.line.Say(m.now(), "wrap on")
		} else {
			m.line.Say(m.now(), "wrap off: "+m.sideKeys()+" scroll sideways")
		}
	case "toggle_numbers":
		m.relayout(func() { m.numbers = !m.numbers })
	case "scroll_left":
		m.scrollSide(a, -sideStep)
	case "scroll_right":
		m.scrollSide(a, sideStep)
	case "edit_here":
		return m.editHere()
	}
	return nil
}

// sideKeys are the keys that scroll sideways, to say them.
func (m *Model) sideKeys() string {
	var ks []string
	for _, a := range []keymap.Action{"scroll_left", "scroll_right"} {
		if k := m.km.Keys(a); len(k) > 0 {
			ks = append(ks, k[0])
		}
	}
	return strings.Join(ks, " ")
}

// relayout changes how the lines are laid out, and keeps the line at the
// top of the screen there.
func (m *Model) relayout(change func()) {
	v := m.view
	t := m.layout(v)
	line := 0
	if t != nil {
		line = t.rowLine(v.top)
	}
	change()
	if t = m.layout(v); t != nil {
		v.top = max(0, min(t.rowOf(line), len(t.rows)-m.viewerRoom()))
	}
}

// scrollSide scrolls the lines sideways by d cells, when they are not
// wrapped.
func (m *Model) scrollSide(a keymap.Action, d int) {
	v := m.view
	t := m.layout(v)
	switch {
	case t == nil:
	case m.wrap:
		m.line.Refuse(m.now(), m.km.Help(a)+": the lines are wrapped")
	default:
		v.left = max(0, min(v.left+d, t.maxWidth-t.width))
	}
}

// editHere opens the editor on the file at the line at the top of the
// screen.
func (m *Model) editHere() tea.Cmd {
	args, ok := m.editArgs()
	if !ok {
		return nil
	}
	return m.execute("edit", filepath.Dir(m.view.path), args, true)
}

// editArgs is the editor's command for the viewer's file at the line at the
// top of the screen; it is refused, with why, inside a zip, whose files
// are not on the disk, and with no editor set.
func (m *Model) editArgs() ([]string, bool) {
	v := m.view
	switch {
	case inArchive(v.path):
		m.line.Refuse(m.now(), m.km.Help("edit")+": "+notOnDisk)
		return nil, false
	case len(m.set.Editor) == 0:
		m.line.Refuse(m.now(), "edit: no editor is set")
		return nil, false
	}
	line := 1
	if t := m.layout(v); t != nil {
		line = t.rowLine(v.top) + 1
	}
	vars := m.programVars(filepath.Dir(v.path), []string{v.path})
	vars.Line = line
	args, err := command.Expand(m.set.Editor, vars)
	if err != nil {
		m.line.Refuse(m.now(), "edit: "+err.Error())
		return nil, false
	}
	return args, true
}

// scrollViewer moves the viewer by d rows, within its text.
func (m *Model) scrollViewer(d int) {
	s := m.viewerScroller()
	s.set(s.first + d)
}

// closeViewer closes the viewer; its image is taken away.
func (m *Model) closeViewer() tea.Cmd {
	cmd := m.syncSlot(&m.view.slot, nil, image.Point{})
	m.view.cancel()
	m.view = nil
	m.drag = nil
	return cmd
}

// viewerRoom is how many lines the viewer shows.
func (m *Model) viewerRoom() int { return max(m.height-2-2, 0) }

// viewerImageRoom is the cells an image in the viewer may take.
func (m *Model) viewerImageRoom() image.Point {
	return image.Pt(max(m.width-3, 0), max(m.viewerRoom()-1, 0))
}

// viewerTotal is how many rows the viewer's text has.
func (m *Model) viewerTotal(v *viewState) int {
	if t := m.layout(v); t != nil {
		return len(t.rows)
	}
	return 0
}

// drawViewer draws the viewer over the body.
func (m *Model) drawViewer() []string {
	v := m.view
	h := max(m.height-2, 0)
	if t := m.layout(v); t != nil {
		v.top = max(0, min(v.top, len(t.rows)-m.viewerRoom()))
		return m.framedBy(v.title, m.width, h, true, v.top, len(t.rows), func(n int) string { return m.viewerRow(v, t, n) })
	}
	body := []string{m.st.label.Render("reading…")}
	if v.cur != nil {
		body = m.shownBody(v.cur, &v.slot, m.width-3, h-2)
	}
	return m.framed(v.title, body, m.width, h, true, v.top)
}

// rowAt is the row of the file at path in a pane showing its directory,
// as its own or open in its tree.
func (m *Model) rowAt(path string) (row, bool) {
	dir, base := filepath.Dir(path), filepath.Base(path)
	for _, pn := range m.panes {
		d := pn.tab().listingAt(dir)
		if d == nil {
			continue
		}
		if i := d.index(base); i >= 0 {
			return d.list[i], true
		}
	}
	return row{}, false
}

// viewerStatus is what the status line says at its right while the viewer
// is open: the line at the top of the screen, how the text is shown, and
// what is searched for.
func (m *Model) viewerStatus() []string {
	v := m.view
	var parts []string
	if t := m.layout(v); t != nil {
		parts = append(parts, fmt.Sprintf("line %d/%d", t.rowLine(v.top)+1, t.real))
		if m.wrap {
			parts = append(parts, "wrap")
		} else if v.left > 0 {
			parts = append(parts, fmt.Sprintf("col %d", v.left+1))
		}
		if v.query != "" {
			parts = append(parts, "/"+name.Display(v.query))
		}
	}
	return parts
}
