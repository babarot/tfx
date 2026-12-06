package tui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/name"
	"github.com/babarot/tfx/internal/preview"
	"github.com/babarot/tfx/internal/theme"
)

// The preview shows the file under the active pane's cursor: in place of
// the other pane ("other"), or below both panes ("split"). It reads the
// file's head through the engine in a command, so a slow volume does not
// stop the screen, and drops a result that is not for the file under the
// cursor any more.
//
// An image is drawn with the kitty graphics protocol when the terminal
// answers the query sent at start, and with half blocks otherwise. The
// image is sent once for its size, and taken away while a popup is open:
// the placeholders carry the image's ID in their color, which the dimmed
// screen behind a popup would change.

// How much of a file the preview and the viewer read.
const (
	previewHead  = 64 << 10
	previewImage = 32 << 20
	viewerHead   = 8 << 20
)

// shown is a file's head as a preview or the viewer shows it. Everything
// that takes time (reading, decoding, highlighting) is done in the
// command that reads it, never while drawing.
type shown struct {
	path string
	kind preview.Kind
	err  error
	img  image.Image
	// size is the file's size, read the bytes the lines show of it: a
	// note says so when they are fewer.
	size, read int64
	// lines are the text's lines as shown: highlighted or plain, or a hex
	// dump; light is the theme they were made in.
	lines []string
	light bool
	// noted are lines with the note that they are cut, made once.
	noted []string
	// blocks caches the image in half blocks, for the cells it was drawn
	// in: drawing reads every pixel, and the screen is drawn often.
	blocks     []string
	blocksRoom image.Point
}

// shownLines are the lines of s's text, with a note when they show only
// the head of the file.
func (m *Model) shownLines(s *shown) []string {
	if s.read >= s.size || len(s.lines) == 0 {
		return s.lines
	}
	if s.noted == nil {
		note := m.st.label.Render(fmt.Sprintf("(the first %s of %s)", human(s.read), human(s.size)))
		s.noted = append(slices.Clip(s.lines), note)
	}
	return s.noted
}

// previewState is the preview: whether it is on, and the file it shows.
type previewState struct {
	on bool
	// gen numbers the reads, so that a read for a file the cursor left is
	// dropped; cancel stops that read.
	gen    uint64
	cancel context.CancelFunc
	// want is the file the cursor is on (its path, size and time, and the
	// theme), cur what is shown of it; cur is nil until it is read.
	want string
	cur  *shown
	slot imageSlot
	// top is the first line shown, for the wheel and the scrollbar.
	top int
}

// peekedMsg is a file's head, read for a preview (gen) or the viewer.
type peekedMsg struct {
	gen    uint64
	viewer bool
	s      *shown
}

// previewDelay is how long the preview waits before it reads, so that
// moving through files with a key held reads only where it stops.
var previewDelay = 60 * time.Millisecond

// How long highlighting may take, in the preview and in the viewer,
// before the text is shown plain.
const (
	previewBudget = 500 * time.Millisecond
	viewerBudget  = 2 * time.Second
)

// decoding lets one image be decoded at a time: an image can take a
// hundred megabytes decoded.
var decoding = make(chan struct{}, 1)

// peek reads path's head in a command: n bytes, more for an image. It
// stops, and gives nothing, once ctx is done.
func (m *Model) peek(ctx context.Context, path string, size int64, n int, gen uint64, viewer bool) tea.Cmd {
	eng, pal, light := m.eng, m.palette(), m.light
	delay := previewDelay
	if viewer {
		delay = 0
	}
	return func() tea.Msg {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
		}
		s := &shown{path: path, size: size, light: light}
		if _, _, in := model.SplitArchive(path); model.IsZip(path) && !in && !viewer {
			s.kind = preview.KindArchive
			var es []model.Entry
			es, s.err = eng.List(ctx, path+model.ArchiveMark)
			if ctx.Err() != nil {
				return nil
			}
			s.lines, s.read = archiveLines(es, pal), size
			return peekedMsg{gen: gen, viewer: viewer, s: s}
		}
		data, err := eng.Peek(ctx, path, n)
		if ctx.Err() != nil {
			return nil
		}
		s.err = err
		if err == nil {
			s.kind = preview.Detect(data)
		}
		if s.kind == preview.KindImage {
			if int64(len(data)) < size && size <= previewImage {
				data, s.err = eng.Peek(ctx, path, previewImage)
			}
			if s.err == nil {
				select {
				case <-ctx.Done():
					return nil
				case decoding <- struct{}{}:
				}
				if ctx.Err() == nil {
					s.img, s.err = preview.Decode(data)
				}
				<-decoding
				if ctx.Err() != nil {
					return nil
				}
				// An image that cannot be decoded is shown as hex;
				// one too large says so.
				if s.err != nil && !errors.Is(s.err, preview.ErrTooLarge) {
					s.kind, s.err = preview.KindBinary, nil
				}
			}
		}
		switch {
		case s.err != nil:
		case s.kind == preview.KindText:
			s.read = int64(len(data))
			if viewer && len(data) > highlightMax {
				s.lines = preview.Plain(string(data))
			} else {
				budget := previewBudget
				if viewer {
					budget = viewerBudget
				}
				s.lines, _ = preview.TextUntil(ctx, filepath.Base(path), string(data), pal, time.Now().Add(budget))
			}
		case s.kind == preview.KindBinary:
			hexMax := 4 << 10
			if viewer {
				hexMax = 1 << 20
			}
			s.read = int64(min(len(data), hexMax))
			s.lines = preview.Hex(data[:s.read])
		}
		if ctx.Err() != nil {
			return nil
		}
		return peekedMsg{gen: gen, viewer: viewer, s: s}
	}
}

// previewTarget is the file under the active pane's cursor that the
// preview shows, with its size and a key that changes when the file does;
// "" when there is none, as on a directory, with why.
func (m *Model) previewTarget() (path string, size int64, key, why string) {
	p := m.panes[m.active].tab()
	r, ok := p.current()
	switch {
	case !p.loaded || p.err != nil || !ok || r.gone:
		return "", 0, "", ""
	case r.Kind == model.KindDir:
		return "", 0, "", r.disp + "/ is a directory"
	case r.Kind == model.KindOther:
		return "", 0, "", r.disp + " is a device, a socket or a pipe"
	}
	path = r.path()
	return path, r.Size, fmt.Sprintf("%s\x00%d\x00%d", path, r.Size, r.ModTime.UnixNano()), ""
}

// syncPreview reads the file under the cursor when it is not the one
// shown, and sends or takes away the images: it runs after every message.
func (m *Model) syncPreview() tea.Cmd {
	var cmds []tea.Cmd
	pv := &m.preview
	if pv.on && m.view == nil {
		path, size, key, _ := m.previewTarget()
		if path != "" {
			key += fmt.Sprintf("\x00%t", m.light) // the highlight's colors
		}
		if key != pv.want {
			if pv.cancel != nil {
				pv.cancel()
				pv.cancel = nil
			}
			// The same file, changed or in the other theme, stays shown
			// until it is read again.
			if pv.cur == nil || pv.cur.path != path {
				pv.cur, pv.top = nil, 0
			}
			pv.want = key
			pv.gen++
			if path != "" {
				ctx, cancel := context.WithCancel(context.Background())
				pv.cancel = cancel
				cmds = append(cmds, m.peek(ctx, path, size, previewHead, pv.gen, false))
			}
		}
	}
	if v := m.view; v != nil && v.sizeLater {
		if r, ok := m.rowAt(v.path); ok && !r.pending {
			v.size, v.sizeLater = r.Size, false
			v.gen++
			cmds = append(cmds, m.peek(v.ctx, v.path, v.size, viewerHead, v.gen, true))
		}
	}
	if v := m.view; v != nil && v.refresh {
		// The editor may have changed the file.
		v.refresh = false
		if r, ok := m.rowAt(v.path); ok && !r.pending {
			v.size = r.Size
		}
		v.gen++
		cmds = append(cmds, m.peek(v.ctx, v.path, v.size, viewerHead, v.gen, true))
	}
	if v := m.view; v != nil && v.cur != nil && v.cur.kind == preview.KindText && v.cur.light != m.light && !v.rereading {
		v.rereading = true
		v.gen++
		cmds = append(cmds, m.peek(v.ctx, v.path, v.size, viewerHead, v.gen, true))
	}
	// One image at most is on the screen: the viewer's, else the
	// preview's.
	var vs, ps *shown
	if m.view != nil {
		vs = m.view.cur
	} else if pv.on {
		ps = pv.cur
	}
	cmds = append(cmds, m.syncSlot(&m.preview.slot, ps, m.previewImageRoom()))
	if m.view != nil {
		cmds = append(cmds, m.syncSlot(&m.view.slot, vs, m.viewerImageRoom()))
	}
	return tea.Batch(cmds...)
}

// previewed takes a file's head that was read.
func (m *Model) previewed(msg peekedMsg) {
	if msg.viewer {
		// Only the latest read of the file: an earlier one may end later.
		if m.view != nil && m.view.path == msg.s.path && msg.gen == m.view.gen {
			// The match stood on was of the text before: the search goes on
			// from the top of the screen.
			m.view.cur, m.view.rereading, m.view.hit = msg.s, false, false
		}
		return
	}
	if msg.gen == m.preview.gen {
		m.preview.cur, m.preview.cancel = msg.s, nil
	}
}

// previewBox is where the preview is drawn: x, y, width and height; all
// zero when it is not.
func (m *Model) previewBox() (x, y, w, h int) {
	bodyH := m.bodyHeight()
	if !m.preview.on || bodyH <= 0 || m.height == 1 {
		return 0, 0, 0, 0
	}
	if m.set.PreviewSplit {
		ph := int(float64(bodyH)*m.splitShare() + 0.5)
		// The panes keep their least rows when there is room for both.
		if bodyH-minPaneHeight >= 3 {
			ph = min(ph, bodyH-minPaneHeight)
		}
		if ph < 3 {
			return 0, 0, 0, 0
		}
		return 0, 1 + bodyH - ph, m.width, ph
	}
	lw := m.leftWidth()
	if m.active == 0 {
		return lw, 1, m.width - lw, bodyH
	}
	return 0, 1, lw, bodyH
}

// paneHeight is the height of the panes, less a split preview.
func (m *Model) paneHeight() int {
	bodyH := m.bodyHeight()
	if _, _, w, h := m.previewBox(); w > 0 && m.set.PreviewSplit {
		return bodyH - h
	}
	return bodyH
}

// previewImageRoom is the cells an image in the preview may take.
func (m *Model) previewImageRoom() image.Point {
	_, _, w, h := m.previewBox()
	// The frame, the scrollbar's column, and the line under the image.
	return image.Pt(max(w-3, 0), max(h-3, 0))
}

// drawPreview draws the preview box.
func (m *Model) drawPreview(w, h int) []string {
	pv := &m.preview
	title := "preview"
	var body []string
	path, _, _, why := m.previewTarget()
	switch {
	case why != "":
		body = []string{m.st.label.Render(why)}
	case path == "":
	case pv.cur == nil:
		body = []string{m.st.label.Render("reading…")}
	default:
		title = name.Display(filepath.Base(pv.cur.path))
		body = m.shownBody(pv.cur, &pv.slot, w-3, h-2)
	}
	pv.top = max(0, min(pv.top, len(body)-(h-2)))
	return m.framed(title, body, w, h, false, pv.top)
}

// shownBody is what s shows in w by h cells: an image with a line under
// it, or text.
func (m *Model) shownBody(s *shown, slot *imageSlot, w, h int) []string {
	if errors.Is(s.err, preview.ErrTooLarge) {
		return []string{m.st.label.Render(s.err.Error())}
	}
	if s.err != nil {
		return []string{m.st.failure.Render(readError(s.err))}
	}
	switch s.kind {
	case preview.KindEmpty:
		return []string{m.st.label.Render("(empty)")}
	case preview.KindImage:
		b := s.img.Bounds()
		info := m.st.label.Render(fmt.Sprintf("%d×%d pixels · %s", b.Dx(), b.Dy(), human(s.size)))
		var lines []string
		switch {
		case m.drawsImages() && !slot.failed && m.pop != nil:
			// Taken away while a popup is open; blank cells stay.
			lines = make([]string, slot.rows)
		case m.drawsImages() && !slot.failed && slot.sent:
			lines = preview.Placeholders(slot.id, slot.cols, slot.rows)
		case m.drawsImages() && !slot.failed:
			lines = []string{m.st.label.Render("drawing…")}
		default:
			room := image.Pt(w, max(h-1, 1))
			if s.blocks == nil || s.blocksRoom != room {
				s.blocks, s.blocksRoom = preview.HalfBlocks(s.img, room.X, room.Y), room
			}
			lines = s.blocks
		}
		return append(lines, info)
	}
	lines := m.shownLines(s)
	switch s.kind {
	case preview.KindBinary:
		lines = append([]string{m.st.label.Render(fmt.Sprintf("binary · %s", human(s.size)))}, lines...)
	case preview.KindArchive:
		lines = append(lines, "", m.st.label.Render("enter opens it as a read-only directory"))
	}
	return lines
}

// archiveLines are the lines of a zip's preview: what is at its top, a
// directory with a / after it.
func archiveLines(es []model.Entry, pal theme.Palette) []string {
	base := lipgloss.NewStyle().Background(lipgloss.Color(pal.Base))
	dir := base.Foreground(lipgloss.Color(pal.Blue))
	lines := []string{base.Foreground(lipgloss.Color(pal.Dim)).Render(fmt.Sprintf("zip · %d at its top", len(es)))}
	for _, e := range es {
		n := name.Display(e.Name)
		if e.Kind == model.KindDir {
			lines = append(lines, dir.Render(n+"/"))
			continue
		}
		lines = append(lines, n)
	}
	return lines
}

// framed draws lines in a frame of w by h cells with title on its top edge,
// from the line top; focused draws its frame in the accent color. The
// last column inside is the scrollbar's.
func (m *Model) framed(title string, lines []string, w, h int, focused bool, top int) []string {
	return m.framedBy(title, w, h, focused, top, len(lines), func(n int) string { return lines[n] })
}

// framedBy is framed for total lines that at gives, called only for those
// shown: a long text is not made line by line to be drawn from one.
func (m *Model) framedBy(title string, w, h int, focused bool, top, total int, at func(n int) string) []string {
	out := make([]string, h)
	for i := range out {
		out[i] = m.st.base.Width(w).Render("")
	}
	if h < 2 || w < 4 {
		return out
	}
	border := m.st.border
	if focused {
		border = m.st.focus
	}
	inner := w - 2
	t := " " + ansi.Truncate(title, max(inner-3, 1), "…") + " "
	var edge line
	edge.add(border, "╭")
	edge.add(m.st.pathOff, t)
	edge.add(border, strings.Repeat("─", max(inner-ansi.StringWidth(t), 0)))
	edge.add(border, "╮")
	out[0] = edge.fill(m.st.base, w)
	var bottom line
	bottom.add(border, "╰"+strings.Repeat("─", inner)+"╯")
	out[h-1] = bottom.fill(m.st.base, w)
	room := h - 2
	for i := 1; i < h-1; i++ {
		var l line
		l.add(border, "│")
		text := ""
		if n := top + i - 1; n < total {
			text = at(n)
		}
		l.addRaw(m.raw(text), inner-1, m.st.fgSGR+m.st.bgSGR)
		l.addLine(m.scrollCell(i-1, room, top, total))
		l.add(border, "│")
		out[i] = l.fill(m.st.base, w)
	}
	return out
}

// raw is text drawn with escapes of its own (a highlighted line, half
// blocks, placeholders) made to keep the theme's background: where it
// gives the background back to the terminal, the theme's is set again.
func (m *Model) raw(text string) string {
	fg, bg := m.st.fgSGR, m.st.bgSGR
	text = strings.NewReplacer(
		"\x1b[39;49m", fg+bg,
		"\x1b[39;23m", "\x1b[23m"+fg,
		"\x1b[39m", fg,
		"\x1b[49m", bg,
	).Replace(text)
	return fg + bg + text
}

// addRaw appends text, which has escapes of its own, cut or padded to w
// cells; after it the colors are reset and set to base, an SGR.
func (l *line) addRaw(text string, w int, base string) {
	tw := ansi.StringWidth(text)
	if tw > w {
		text = ansi.Truncate(text, w, "")
		tw = ansi.StringWidth(text)
	}
	l.s += text + "\x1b[m" + base
	l.w += tw
	if tw < w {
		l.s += strings.Repeat(" ", w-tw)
		l.w += w - tw
	}
}

// imageSlot is an image sent to a terminal that draws images: its ID, the
// cells it is drawn on, and whether it is on the terminal now.
type imageSlot struct {
	// of is the shown file the image is of; id, cols and rows are of the
	// image encoded, seq the sequence that sends it.
	of             *shown
	id, cols, rows int
	seq            string
	sent, encoding bool
	// failed says the image could not be encoded: it is drawn in half
	// blocks.
	failed bool
}

// encodedMsg is an image encoded for the terminal.
type encodedMsg struct {
	slot           *imageSlot
	of             *shown
	id, cols, rows int
	seq            string
	err            error
}

// syncSlot brings slot in step with s, shown in room cells: it encodes the
// image anew when the image or its cells change, sends it when it can be
// seen, and takes it away when not.
func (m *Model) syncSlot(slot *imageSlot, s *shown, room image.Point) tea.Cmd {
	if !m.drawsImages() {
		return nil
	}
	var cmds []tea.Cmd
	wantImage := s != nil && s.kind == preview.KindImage && s.img != nil && room.X > 0 && room.Y > 0
	if !wantImage {
		if slot.sent {
			cmds = append(cmds, m.gfx(preview.DeleteImages([]int{slot.id})))
		}
		*slot = imageSlot{}
		return tea.Batch(cmds...)
	}
	if slot.failed && slot.of == s {
		return nil // drawn in half blocks
	}
	b := s.img.Bounds()
	cols, rows := preview.Cells(b.Dx(), b.Dy(), room.X, room.Y, m.cellPixels())
	if slot.of != s || slot.cols != cols || slot.rows != rows {
		if !slot.encoding || slot.of != s {
			if slot.sent {
				cmds = append(cmds, m.gfx(preview.DeleteImages([]int{slot.id})))
			}
			*slot = imageSlot{of: s, encoding: true, cols: cols, rows: rows}
			img, cell, known := s.img, m.cellPixels(), m.cell != (image.Point{})
			id := nextImageID()
			cmds = append(cmds, func() tea.Msg {
				seq, err := preview.Kitty(img, id, cols, rows, cell, known)
				return encodedMsg{slot: slot, of: s, id: id, cols: cols, rows: rows, seq: seq, err: err}
			})
		}
		return tea.Batch(cmds...)
	}
	visible := m.pop == nil && !m.lent
	switch {
	case visible && !slot.sent && slot.seq != "":
		slot.sent = true
		cmds = append(cmds, m.gfx(slot.seq))
	case !visible && slot.sent:
		slot.sent = false
		cmds = append(cmds, m.gfx(preview.DeleteImages([]int{slot.id})))
	}
	return tea.Batch(cmds...)
}

// encoded takes an image encoded, if it is still the one wanted.
func (m *Model) encoded(msg encodedMsg) {
	s := msg.slot
	if s.of != msg.of || s.cols != msg.cols || s.rows != msg.rows || !s.encoding {
		return
	}
	s.encoding = false
	if msg.err != nil {
		m.log.Debug("cannot encode an image", "err", msg.err.Error())
		s.failed = true
		return
	}
	s.id, s.seq = msg.id, msg.seq
}

// cellPixels is the pixels of a cell, as the terminal said, or a guess.
func (m *Model) cellPixels() image.Point {
	if m.cell != (image.Point{}) {
		return m.cell
	}
	return image.Pt(10, 20)
}

// The query sent at start: how many pixels a cell is, and whether the
// terminal draws images with the kitty graphics protocol. A terminal that
// does answers the one pixel image's query with OK; one that does not
// says nothing, as does a multiplexer that does not pass it through.
const kittyQueryID = 31

var terminalQuery = ansi.WindowOp(16) + ansi.KittyGraphics([]byte("AAAA"),
	fmt.Sprintf("i=%d", kittyQueryID), "s=1", "v=1", "a=q", "t=d", "f=24")

// terminalAnswer takes the terminal's answers to the query.
func (m *Model) terminalAnswer(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case uv.CellSizeEvent:
		if msg.Width > 0 && msg.Height > 0 {
			m.cell = image.Pt(msg.Width, msg.Height)
		}
	case tea.ColorProfileMsg:
		// The placeholders carry the image's ID in a 24-bit color, which
		// a profile with fewer colors would change.
		m.lowColor = msg.String() != "TrueColor"
	case uv.KittyGraphicsEvent:
		if msg.Options.ID == kittyQueryID && strings.HasPrefix(string(msg.Payload), "OK") && !m.set.NoPlaceholders {
			m.kitty = true
			m.log.Debug("the terminal draws images")
		}
	default:
		return false
	}
	return true
}

// imageIDs numbers the images sent; they start from a number of the
// process, imageSeed, so that two tfx in one terminal do not share one.
var (
	imageIDs  uint32
	imageSeed = uint32(os.Getpid()&0xff) << 16
)

// nextImageID is a new image ID, which fits the 24 bits of the color the
// placeholders carry it in.
func nextImageID() int {
	for {
		imageIDs++
		if id := int((imageSeed + imageIDs) & 0xffffff); id != 0 && id != kittyQueryID {
			return id
		}
	}
}

// bye quits, after taking away the images on the terminal: a terminal
// keeps an image until told to free it.
func (m *Model) bye() tea.Cmd {
	if m.cmdStop != nil {
		m.cmdStop()
	}
	m.stopQuickLook()
	m.closeTrees()
	var ids []int
	for _, slot := range []*imageSlot{&m.preview.slot, m.viewSlot()} {
		if slot != nil && slot.sent {
			ids = append(ids, slot.id)
		}
	}
	if len(ids) == 0 {
		return tea.Quit
	}
	return tea.Sequence(m.gfx(preview.DeleteImages(ids)), tea.Quit)
}

func (m *Model) viewSlot() *imageSlot {
	if m.view == nil {
		return nil
	}
	return &m.view.slot
}

// previewLines are the lines of the preview's body, for its scroller.
func (m *Model) previewLines() int {
	pv := &m.preview
	if pv.cur == nil || pv.cur.err != nil || pv.cur.kind == preview.KindImage {
		return 0
	}
	n := len(m.shownLines(pv.cur))
	switch pv.cur.kind {
	case preview.KindBinary:
		n++
	case preview.KindArchive:
		n += 2
	}
	return n
}

// previewScroller is the preview's body as a scroller.
func (m *Model) previewScroller() scroller {
	_, _, _, h := m.previewBox()
	room := max(h-2, 0)
	total := m.previewLines()
	return scroller{first: m.preview.top, room: room, total: total, set: func(first int) {
		m.preview.top = max(0, min(first, total-room))
	}}
}

// viewerScroller is the viewer's text as a scroller.
func (m *Model) viewerScroller() scroller {
	// Bound to the viewer open now: a drag outlives nothing it scrolls.
	v, room := m.view, m.viewerRoom()
	return scroller{first: v.top, room: room, total: m.viewerTotal(v), set: func(first int) {
		v.top = max(0, min(first, m.viewerTotal(v)-room))
	}}
}

// drawsImages says the terminal draws the images: it speaks the kitty
// graphics protocol, and the colors that carry an image's ID reach it.
func (m *Model) drawsImages() bool { return m.kitty && !m.lowColor }
