package tui

import (
	"context"
	"image"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/name"
	"github.com/babarot/tfx/internal/preview"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// The viewer shows a whole file over the panes, to read it: text
// highlighted (plain past highlightMax), a hex dump of a binary file, an
// image as large as the screen lets it. The nav keys scroll it; esc and
// quit close it.

// highlightMax is the most text the viewer highlights; a longer text is
// shown plain.
const highlightMax = 256 << 10

// viewState is the viewer open: the file, what is read of it, and the
// first line shown. ctx is done when it closes; rereading says the text is
// being highlighted again for another theme.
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
	top       int
	slot      imageSlot
}

// openViewer opens the viewer on the file at path.
func (m *Model) openViewer(path string, size int64, sizeLater bool) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.view = &viewState{path: path, title: name.Display(filepath.Base(path)), size: size, sizeLater: sizeLater, ctx: ctx, cancel: cancel}
	return m.peek(ctx, path, size, viewerHead, 0, true)
}

// viewerLines are the lines of the viewer's text.
func (m *Model) viewerLines(v *viewState) []string {
	if v.cur == nil || v.cur.err != nil {
		return nil
	}
	return m.shownLines(v.cur)
}

// viewerKey takes a key while the viewer is open.
func (m *Model) viewerKey(k string) tea.Cmd {
	if k == keymap.Back || m.km.Matches("quit", k) {
		return m.closeViewer()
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

// scrollViewer moves the viewer by d lines, within its text.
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

// drawViewer draws the viewer over the body.
func (m *Model) drawViewer() []string {
	v := m.view
	h := max(m.height-2, 0)
	var body []string
	switch {
	case v.cur == nil:
		body = []string{m.st.label.Render("reading…")}
	case v.cur.err != nil || v.cur.kind == preview.KindImage || v.cur.kind == preview.KindEmpty:
		body = m.shownBody(v.cur, &v.slot, m.width-3, h-2)
	default:
		body = m.viewerLines(v)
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
