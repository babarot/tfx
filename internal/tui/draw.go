package tui

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/name"
	"github.com/babarot/tfx/internal/theme"
	"github.com/babarot/tfx/internal/tui/statusline"
)

// The screen is, from the top: the header with the two panes' paths, the
// two panes side by side, the log area, and the status line.

// LogRowsShare, as Settings.LogRows, gives the log area logShare of the
// rows between the header and the status line, its frame included, and
// minLogRows records at least. A terminal shorter than logMinHeight gets
// no log area, so that the panes keep their rows. They are constants:
// what fits a screen is not a matter of taste.
const (
	LogRowsShare = -1
	logShare     = 0.2
	minLogRows   = 4
	logMinHeight = 20
)

// render draws the screen, each line as wide as the terminal.
func (m *Model) render() string {
	s, _ := m.frame()
	return s
}

// frame draws the screen, and says where the terminal's cursor goes: in a
// popup's text box, or nowhere. Each part is a layer of a compositor,
// which the mouse asks what is under the pointer, so that what is clicked
// is what is drawn there.
func (m *Model) frame() (string, *tea.Cursor) {
	m.comp = nil
	if m.width <= 0 || m.height <= 0 {
		return "", nil
	}
	if m.logOpen && m.logHeight() == 0 {
		m.closeLog() // no room for the log area any more
	}
	dim := m.pop != nil || m.logOpen
	layer := func(id string, lines []string, x, y int) *lipgloss.Layer {
		if dim {
			lines = m.dimmed(lines)
		}
		return lipgloss.NewLayer(strings.Join(lines, "\n")).ID(id).X(x).Y(y)
	}
	layers := []*lipgloss.Layer{layer(layerHeader, []string{m.header()}, 0, 0)}
	bodyH := m.bodyHeight()
	if m.height == 1 {
		bodyH = 0
	}
	lw := m.leftWidth()
	px, py, pw, ph := m.previewBox()
	paneH := m.paneHeight()
	if bodyH > 0 {
		for i, pn := range m.panes {
			p := pn.tab()
			x, w := 0, lw
			if i == 1 {
				x, w = lw, m.width-lw
			}
			if pw > 0 && !m.set.PreviewSplit && x == px {
				continue // the preview is in its place
			}
			layers = append(layers, layer(layerPanes[i], m.drawPane(p, m.active == i, w, paneH), x, 1))
		}
		if pw > 0 {
			layers = append(layers, m.rawLayer(layerPreview, m.drawPreview(pw, ph), px, py, dim))
		}
		if m.view != nil {
			layers = append(layers, m.rawLayer(layerViewer, m.drawViewer(), 0, 1, dim).Z(1))
		}
		if jl := m.drawJobList(); len(jl) > 0 {
			w := ansi.StringWidth(jl[0])
			layers = append(layers, layer(layerJobs, jl, m.width-w-1, 1+bodyH-len(jl)-1).Z(1))
		}
	}
	if logH := m.logHeight(); logH > 0 {
		layers = append(layers, layer(layerLog, m.drawLog(m.width), 0, 1+bodyH))
	}
	if m.logOpen {
		rows := m.logOpenRows()
		layers = append(layers, lipgloss.NewLayer(strings.Join(m.drawLogOpen(rows), "\n")).ID(layerLogOpen).X(0).Y(m.height-1-rows).Z(2))
	}
	if m.height > 1 {
		// The status line stays bright under the open log: it may say
		// the failure the log is read for.
		status := []string{m.status()}
		if m.pop != nil {
			status = m.dimmed(status)
		}
		layers = append(layers, lipgloss.NewLayer(status[0]).ID(layerStatus).X(0).Y(m.height-1))
	}
	var cur *tea.Cursor
	if m.pop != nil {
		m.box = m.drawPopup()
		layers = append(layers, lipgloss.NewLayer(strings.Join(m.box.lines, "\n")).ID(layerPopup).X(m.box.x).Y(m.box.y).Z(2))
		cur = m.box.cursor
	} else if m.search != nil && m.height > 1 {
		_, cur = m.searchLine()
	}
	m.comp = lipgloss.NewCompositor(layers...)
	// A canvas the size of the screen: what would reach past it, such as a
	// popup on a tiny terminal, is cut there.
	return lipgloss.NewCanvas(m.width, m.height).Compose(m.comp).Render(), cur
}

// The layers of the screen, by ID.
const (
	layerHeader  = "header"
	layerLog     = "log"
	layerLogOpen = "log-open"
	layerPreview = "preview"
	layerViewer  = "viewer"
	layerJobs    = "jobs"
	layerStatus  = "status"
	layerPopup   = "popup"
)

var layerPanes = [2]string{"left", "right"}

// dimmed is lines in one faint color, as the screen is drawn under a
// popup: what is behind takes no keys, and says so by its color.
// rawLayer is a layer of lines with escapes of their own, such as image
// placeholders: dimmed behind a popup, where an image is taken away, its
// cells are drawn blank before (see shownBody).
func (m *Model) rawLayer(id string, lines []string, x, y int, dim bool) *lipgloss.Layer {
	if dim {
		lines = m.dimmed(lines)
	}
	return lipgloss.NewLayer(strings.Join(lines, "\n")).ID(id).X(x).Y(y)
}

// sgrColor is the SGR that sets a color, "#rrggbb", as the foreground
// (38) or the background (48).
func sgrColor(sgr int, hex string) string {
	var r, g, b int
	if _, err := fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b); err != nil {
		return ""
	}
	return fmt.Sprintf("\x1b[%d;2;%d;%d;%dm", sgr, r, g, b)
}

func (m *Model) dimmed(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = m.st.dimAll.Render(ansi.Strip(l))
	}
	return out
}

// shownPath is a path as the screen shows it: home as ~, and every part
// as name.Display shows a name.
func (m *Model) shownPath(path string) string {
	return name.Display(tilde(path, m.set.Home))
}

// drawPane draws p in a frame w cells wide and h high: its path and volume
// on the top edge, the column heads, the rows with a scrollbar column, and
// on the bottom edge how p lists its directory and where the cursor is.
func (m *Model) drawPane(p *tab, active bool, w, h int) []string {
	lines := make([]string, h)
	for i := range lines {
		lines[i] = m.st.base.Width(w).Render("")
	}
	if h < 3 || w < 4 {
		return lines
	}
	border := m.st.border
	if active {
		border = m.st.focus
	}
	inner := w - 2

	// The top edge: the path, and the volume at the right.
	note := ""
	if p.loaded && p.vol.FSType != "" {
		note = " " + p.vol.FSType
		if p.vol.Network {
			note += " · network"
		}
		if p.vol.ReadOnly {
			note += " · read only"
		}
		note += " "
	}
	pathStyle := m.st.pathOff
	if active {
		pathStyle = m.st.pathOn
	}
	room := max(inner-ansi.StringWidth(note)-3, 1)
	title := " " + fitLeft(m.shownPath(p.path), room) + " "
	var top line
	top.add(border, "╭")
	top.add(pathStyle, title)
	top.add(border, strings.Repeat("─", max(inner-ansi.StringWidth(title)-ansi.StringWidth(note), 0)))
	top.add(m.st.label, note)
	top.add(border, "╮")
	lines[0] = top.fill(m.st.base, w)

	// The bottom edge: the cursor's row, and the marks with their size.
	rows := p.rows()
	// The entries shown, loading rows left out; on the parent row, or a
	// loading row, which are no entries, only how many there are.
	entries, pos := 0, 0
	for i, r := range rows {
		if !r.loading {
			entries++
			if i <= p.cursor {
				pos++
			}
		}
	}
	at := fmt.Sprintf("%d/%d", min(pos, entries), entries)
	if p.cursor < 0 || p.cursor < len(rows) && rows[p.cursor].loading {
		at = fmt.Sprintf("%d", entries)
	}
	count := " " + at + " "
	if marked := p.marked(); len(marked) > 0 {
		var size int64
		for _, r := range marked {
			size += r.Size
		}
		count = fmt.Sprintf(" %s · %d marked %s ", at, len(marked), human(size))
	}
	if entries == 0 || ansi.StringWidth(count) > inner {
		count = ""
	}
	// At the left, how the tab lists where that is not the default; left
	// out where it does not fit with the count.
	order := ""
	if l := orderLabel(p); l != "" {
		order = " " + l + " "
	}
	if ansi.StringWidth(order)+ansi.StringWidth(count) >= inner {
		order = ""
	}
	var bottom line
	bottom.add(border, "╰")
	bottom.add(m.st.label, order)
	bottom.add(border, strings.Repeat("─", inner-ansi.StringWidth(order)-ansi.StringWidth(count)))
	bottom.add(m.st.label, count)
	bottom.add(border, "╯")
	lines[h-1] = bottom.fill(m.st.base, w)

	// The body: column heads, then the rows. The last column of the body
	// is the scrollbar's, kept when every row shows so that the columns do
	// not move when rows come.
	body := inner - 1
	cols := columnsFor(body)
	listRoom := h - 3
	p.scrollInto(listRoom)
	for i := 1; i < h-1; i++ {
		var l line
		l.add(border, "│")
		if i == 1 {
			l.add(m.st.head, cols.head(body))
			l.add(m.st.base, " ")
		} else {
			r := i - 2
			l.addLine(m.drawRowIn(p, rows, active, p.top+r, cols, body))
			l.addLine(m.scrollCell(r, listRoom, p.top, len(rows)-p.low()))
		}
		l.add(border, "│")
		lines[i] = l.fill(m.st.base, w)
	}
	return lines
}

// columns are the widths of a row's parts: the name, the size and the
// time, 0 for a part left out on a narrow pane.
type columns struct{ name, size, mod int }

// A row is the cursor's mark, the mark, a space, the name, then the size
// and the time each after a space and with one after the time.
const (
	rowLead  = 3
	sizeCols = 7
	modCols  = 14
	minName  = 16
)

func columnsFor(w int) columns {
	c := columns{size: sizeCols, mod: modCols}
	c.name = w - rowLead - (1 + sizeCols) - (1 + modCols + 1)
	if c.name < minName {
		c.mod = 0
		c.name = w - rowLead - (1 + sizeCols + 1)
	}
	if c.name < minName {
		c.size = 0
		c.name = w - rowLead
	}
	c.name = max(c.name, 1)
	return c
}

func (c columns) head(w int) string {
	s := strings.Repeat(" ", rowLead) + fit("NAME", c.name)
	if c.size > 0 {
		s += " " + rjust("SIZE", c.size)
	}
	if c.mod > 0 {
		s += " " + fit("MODIFIED", c.mod) + " "
	} else if c.size > 0 {
		s += " "
	}
	return fit(s, w)
}

// drawRow draws line at of p's list, w cells wide.
func (m *Model) drawRow(p *tab, active bool, at int, c columns, w int) line {
	return m.drawRowIn(p, p.rows(), active, at, c, w)
}

// drawRowIn is drawRow with p's rows, made once for every line drawn.
func (m *Model) drawRowIn(p *tab, rows []row, active bool, at int, c columns, w int) line {
	var l line
	i := p.at(at)
	if i == -1 {
		return m.drawParent(p, active, c, w)
	}
	if i >= len(rows) {
		if i == 0 {
			l.add(m.st.base, strings.Repeat(" ", rowLead))
			switch {
			case !p.loaded:
				l.add(m.st.label, "reading…")
			case p.err != nil:
				l.add(m.st.failure, ansi.Truncate(readError(p.err), max(w-rowLead, 0), "…"))
			default:
				l.add(m.st.label, "(empty)")
			}
		}
		l.pad(m.st.base, w)
		return l
	}
	r := rows[i]
	isCur := i == p.cursor
	marked := !r.gone && p.isMarked(r)
	bg := m.st.base
	switch {
	case marked && isCur && active:
		bg = m.st.pickSel
	case marked:
		bg = m.st.pick
	case isCur && active:
		bg = m.st.cursor
	case !r.gone && !r.loading && p.isFreshRow(r, m.now()):
		bg = m.st.fresh
	}
	on := func(s lipgloss.Style) lipgloss.Style { return s.Background(bg.GetBackground()) }

	switch {
	case isCur && active:
		l.add(on(m.st.focus), "▎")
	case isCur:
		l.add(on(m.st.dim), "▏")
	default:
		l.add(bg, " ")
	}
	if marked {
		l.add(on(m.st.mark), "●")
	} else {
		l.add(bg, " ")
	}
	l.add(bg, " ")

	// In a tree, the name comes after its level's indent and the mark of
	// a directory, open or folded; the name's column is what is left.
	nameW := c.name
	if p.tree {
		lead, glyphed := treeCells(r, c)
		l.add(bg, strings.Repeat(" ", lead))
		nameW -= lead
		if glyphed {
			glyph := strings.Repeat(" ", treeGlyph)
			switch {
			case p.openAt(r) != nil:
				glyph = "▾ "
			case !r.gone && r.Kind == model.KindDir:
				glyph = "▸ "
			}
			l.add(on(m.st.arrow), glyph)
			nameW -= treeGlyph
		}
	}
	if r.loading {
		l.add(on(m.st.label), fit("reading…", nameW))
		l.pad(bg, w)
		return l
	}
	shown := r.disp
	if r.Kind == model.KindDir {
		shown += "/"
	}
	if r.gone || r.left {
		tag := " (gone)"
		if r.left {
			tag = " (left by tfx)"
		}
		n := ansi.Truncate(shown, max(nameW-len(tag), 1), "…")
		l.add(on(m.st.dim), n)
		l.add(on(m.st.failure), tag)
		l.add(bg, strings.Repeat(" ", max(nameW-ansi.StringWidth(n)-len(tag), 0)))
	} else {
		ns := on(m.kindStyle(r.Entry))
		if active && m.matches(r) {
			ns = on(m.st.match)
		}
		if isCur && active {
			ns = ns.Bold(true)
		}
		// The name alone in its style, so that an underline stops at it.
		n := fit(shown, nameW)
		text := strings.TrimRight(n, " ")
		l.add(ns, text)
		l.add(bg, n[len(text):])
	}
	if c.size > 0 {
		size := "-"
		switch {
		case r.pending:
			// Still being read: a mark that does not move.
			size = "·"
		case r.Kind != model.KindDir:
			size = human(r.Size)
		}
		l.add(on(m.st.label), " "+rjust(size, c.size))
	}
	if c.mod > 0 {
		mod := ""
		if r.pending {
			mod = "·"
		} else if !r.ModTime.IsZero() {
			mod = r.ModTime.In(m.loc).Format("06-01-02 15:04")
		}
		l.add(on(m.st.label), " "+fit(mod, c.mod)+" ")
	} else if c.size > 0 {
		l.add(bg, " ")
	}
	l.pad(bg, w)
	return l
}

// treeCells are, for row r of a tree in columns c, how many cells its
// indent takes after the lead of every row, and whether the mark of a
// directory follows it, treeGlyph cells wide: on a narrow pane the indent
// is cut, and the mark left out, so that a name keeps a cell. The drawing
// and the mouse both take them from here.
func treeCells(r row, c columns) (lead int, glyph bool) {
	lead = min(treeLead(r), max(c.name-1, 0))
	return lead, !r.loading && c.name-lead > treeGlyph
}

// readError is why a directory could not be read, in a few words.
func readError(err error) string {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return "cannot read: " + pe.Err.Error()
	}
	return "cannot read: " + err.Error()
}

// kindStyle is the color of an entry's name, from the theme alone: a
// directory, a symbolic link, a program, an archive, an image, the rest.
// drawParent draws the parent row: the way up, in the color of a
// directory, with no size and no time.
func (m *Model) drawParent(p *tab, active bool, c columns, w int) line {
	var l line
	isCur := p.cursor == -1
	bg := m.st.base
	if isCur && active {
		bg = m.st.cursor
	}
	on := func(s lipgloss.Style) lipgloss.Style { return s.Background(bg.GetBackground()) }
	switch {
	case isCur && active:
		l.add(on(m.st.focus), "▎")
	case isCur:
		l.add(on(m.st.dim), "▏")
	default:
		l.add(bg, " ")
	}
	l.add(bg, "  ")
	ns := on(m.kindStyle(model.Entry{Kind: model.KindDir}))
	if isCur && active {
		ns = ns.Bold(true)
	}
	l.add(ns, "..")
	l.pad(bg, w)
	return l
}

func (m *Model) kindStyle(e model.Entry) lipgloss.Style {
	switch {
	case e.Kind == model.KindDir:
		return m.st.kindDir
	case e.Kind == model.KindSymlink:
		return m.st.kindLink
	case e.Kind == model.KindFile && e.Perm&0o111 != 0:
		return m.st.kindExec
	case isArchive(e.Name):
		return m.st.kindArchive
	case isImage(e.Name):
		return m.st.kindImage
	}
	return m.st.text
}

var (
	archiveExts = []string{".zip", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".zst", ".7z", ".rar"}
	imageExts   = []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".bmp", ".tiff", ".svg"}
)

func isArchive(n string) bool { return slices.Contains(archiveExts, strings.ToLower(filepath.Ext(n))) }
func isImage(n string) bool   { return slices.Contains(imageExts, strings.ToLower(filepath.Ext(n))) }

// scrollCell is the scrollbar's cell on row r of a list of room rows that
// shows total rows from first: ↑, the track, the thumb, ↓, as btop draws
// it. It is blank when every row shows or the list is too short for it.
func (m *Model) scrollCell(r, room, first, total int) line {
	return m.scrollCellOn(m.st.base, r, room, first, total)
}

// scrollCellOn is scrollCell on the background of bg.
func (m *Model) scrollCellOn(bg lipgloss.Style, r, room, first, total int) line {
	on := func(s lipgloss.Style) lipgloss.Style { return s.Background(bg.GetBackground()) }
	var l line
	if total <= room || room < 3 {
		l.add(bg, " ")
		return l
	}
	first = max(0, min(first, total-room))
	switch r {
	case 0:
		st := m.st.dim
		if first > 0 {
			st = m.st.arrow
		}
		l.add(on(st), "↑")
	case room - 1:
		st := m.st.dim
		if first < total-room {
			st = m.st.arrow
		}
		l.add(on(st), "↓")
	default:
		from, to := thumbAt(first, room, total, room-2)
		if t := r - 1; t >= from && t < to {
			l.add(on(m.st.thumb), "█")
		} else {
			l.add(on(m.st.track), "│")
		}
	}
	return l
}

// thumbAt places a scrollbar's thumb on a track of length rows, for a view
// of room lines from first out of total, as the rows [from, to). It
// touches an end of the track only when the view is at that end, so that a
// thumb at an end says nothing is past it.
func thumbAt(first, room, total, length int) (from, to int) {
	size := max(1, min(length, (length*room+total/2)/total))
	span, last := length-size, total-room
	from = (first*span + last/2) / last
	if first > 0 && from == 0 && span > 1 {
		from = 1
	}
	if first < last && from == span && span > 1 {
		from = span - 1
	}
	return from, from + size
}

// drawLog draws the log area: the latest records of the log file, as the
// file has them, w cells wide.
func (m *Model) drawLog(w int) []string {
	rows := m.logRows()
	lines := make([]string, rows+2)
	inner := w - 2
	var top line
	top.add(m.st.border, "╭")
	top.add(m.st.logTitle, " log ")
	top.add(m.st.border, strings.Repeat("─", max(inner-5, 0)))
	top.add(m.st.border, "╮")
	lines[0] = top.fill(m.st.base, w)
	var recs []logging.Record
	if m.set.Records != nil {
		recs = m.set.Records.All()
	}
	recs = recs[max(len(recs)-rows, 0):]
	for i := range rows {
		var l line
		l.add(m.st.border, "│")
		l.add(m.st.base, " ")
		var body line
		if i < len(recs) {
			body = m.logLine(recs[i])
		}
		l.addLine(body.cut(max(inner-2, 0)))
		l.pad(m.st.base, inner)
		l.add(m.st.base, " ")
		l.add(m.st.border, "│")
		lines[1+i] = l.fill(m.st.base, w)
	}
	var bottom line
	bottom.add(m.st.border, "╰"+strings.Repeat("─", max(inner, 0))+"╯")
	lines[rows+1] = bottom.fill(m.st.base, w)
	return lines
}

// logLine is a record as the log area shows it: the time, the level, the
// message, and the attributes but the run's.
func (m *Model) logLine(r logging.Record) line {
	var l line
	l.add(m.st.dim, r.Time.In(m.loc).Format("15:04:05")+" ")
	lvl := m.st.label
	switch {
	case r.Level >= slog.LevelError:
		lvl = m.st.failure
	case r.Level >= slog.LevelWarn:
		lvl = m.st.refusal
	case r.Level >= slog.LevelInfo:
		lvl = m.st.info
	}
	l.add(lvl, fmt.Sprintf("%-5s ", r.Level.String()))
	l.add(m.st.logMsg, name.Display(r.Msg))
	var attrs []string
	for _, a := range r.Attrs {
		if a.Key == logging.KeyRun {
			continue
		}
		v := a.Value.String()
		switch a.Key {
		case logging.KeyDir, logging.KeyTo:
			v = tilde(v, m.set.Home)
		case logging.KeyPaths:
			// A job logs its paths one a line.
			ps := strings.Split(v, "\n")
			for i, p := range ps {
				ps[i] = tilde(p, m.set.Home)
			}
			v = strings.Join(ps, ", ")
		default:
			// Other values of several lines, such as what a program wrote
			// to stderr, are read in the log opened.
			if n := strings.Count(v, "\n") + 1; n > 1 {
				v = fmt.Sprintf("[%d lines]", n)
			}
		}
		attrs = append(attrs, a.Key+"="+name.Display(v))
	}
	if len(attrs) > 0 {
		l.add(m.st.label, "  "+strings.Join(attrs, " "))
	}
	return l
}

// status is the last line: what the status line says at the left, the
// active pane's volume, the trash command and the help key at the right.
func (m *Model) status() string {
	if m.search != nil {
		s, _ := m.searchLine()
		return s
	}
	p := m.panes[m.active].tab()
	var right []string
	if m.view != nil {
		right = m.viewerStatus()
	} else if p.loaded && p.vol.FSType != "" {
		v := p.vol.FSType
		if p.vol.Network {
			v += " · network"
		}
		if p.vol.ReadOnly {
			v += " · read only"
		}
		right = append(right, v)
	}
	if m.view == nil {
		trash := "unset"
		if len(m.set.Trash) > 0 {
			trash = filepath.Base(m.set.Trash[0])
		}
		right = append(right, "trash: "+name.Display(trash))
	}
	if keys := m.km.Keys("help"); len(keys) > 0 {
		right = append(right, keys[0]+" keys")
	}
	r := strings.Join(right, " · ") + " "

	kind, text := m.line.Shown(m.now(), m.activities(), "")
	st := m.st.label
	switch kind {
	case statusline.Info:
		st = m.st.info
	case statusline.Refusal:
		st = m.st.refusal
	case statusline.Failure:
		st = m.st.failure
	}
	var l line
	room := max(m.width-ansi.StringWidth(r)-2, 0)
	if text != "" {
		l.add(st, " "+ansi.Truncate(name.Display(text), room, "…"))
	}
	l.pad(m.st.base, max(m.width-ansi.StringWidth(r), 0))
	l.add(m.st.label, r)
	return l.fill(m.st.base, m.width)
}

// activities is the work in progress the status line shows: the jobs,
// when the job list is not drawn.
func (m *Model) activities() []string {
	if m.jobListFits() {
		return nil // the job list shows them
	}
	return m.jobActivities()
}

// line is a line being drawn: styled runs, and how many cells they take.
type line struct {
	s string
	w int
}

// add appends text in st. text has no escape sequence of its own.
func (l *line) add(st lipgloss.Style, text string) {
	if text == "" {
		return
	}
	l.s += st.Render(text)
	l.w += ansi.StringWidth(text)
}

func (l *line) addLine(o line) {
	l.s += o.s
	l.w += o.w
}

// pad fills the line with spaces in st up to w cells.
func (l *line) pad(st lipgloss.Style, w int) {
	if l.w < w {
		l.add(st, strings.Repeat(" ", w-l.w))
	}
}

// cut is the line cut to w cells.
func (l *line) cut(w int) line {
	if l.w <= w {
		return *l
	}
	// A wide character that does not fit is dropped whole, which can
	// leave the line a cell short of w: measure what is left.
	var o line
	o.s = ansi.Truncate(l.s, w, "…")
	o.w = ansi.StringWidth(o.s)
	return o
}

// fill is the line padded or cut to exactly w cells.
func (l *line) fill(st lipgloss.Style, w int) string {
	if l.w > w {
		*l = l.cut(w)
	}
	l.pad(st, w)
	return l.s
}

// fit is s, plain text, cut with "…" or padded to w cells.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
}

// fitLeft is s, plain text, with its start cut and "…" put first when it
// is wider than w cells: the end of a path is the part that tells.
func fitLeft(s string, w int) string {
	sw := ansi.StringWidth(s)
	if sw <= w {
		return s
	}
	return ansi.TruncateLeft(s, sw-w+1, "…")
}

func rjust(s string, w int) string {
	return strings.Repeat(" ", max(w-ansi.StringWidth(s), 0)) + s
}

// human is a size in bytes as a few characters: 512B, 1.5K, 20.0M.
func human(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	f := float64(n)
	for _, u := range []string{"K", "M", "G", "T"} {
		f /= 1024
		if f < 1024 || u == "T" {
			return fmt.Sprintf("%.1f%s", f, u)
		}
	}
	return ""
}

// tilde is path with home written as ~.
func tilde(path, home string) string {
	if home == "" || home == "/" {
		return path
	}
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, home+"/"); ok {
		return "~/" + rest
	}
	return path
}

// styles are the palette's colors given their uses on the screen.
type styles struct {
	base, text, dim, label, head   lipgloss.Style
	name, chipOn, chipOff          lipgloss.Style
	chipShown                      lipgloss.Style
	border, focus, pathOn, pathOff lipgloss.Style
	cursor, pick, pickSel, mark    lipgloss.Style
	fresh                          lipgloss.Style
	kindDir, kindLink, kindExec    lipgloss.Style
	kindArchive, kindImage         lipgloss.Style
	arrow, track, thumb            lipgloss.Style
	info, refusal, failure         lipgloss.Style
	logTitle, logMsg               lipgloss.Style
	// The job list: a name a job acts on, the filled part of its bar, and
	// how far it is.
	jobName, jobBar, jobStat lipgloss.Style
	// network is the file system of a network volume in the list of
	// volumes.
	network lipgloss.Style
	// The screen under a popup, and the popup's parts.
	dimAll, pop, popTitle, popPrompt, popText, popNote, popSel, popSelNote lipgloss.Style
	// fgSGR and bgSGR set the text color and the background, for text
	// with escapes of its own.
	fgSGR, bgSGR string
	// match is a name the search being typed finds.
	match lipgloss.Style
	// The viewer's text, which has escapes of its own: its line numbers,
	// what a search finds, and the match it stands on.
	dimSGR, findSGR, findCurSGR string
}

func newStyles(p theme.Palette) styles {
	c := lipgloss.Color
	base := lipgloss.NewStyle().Background(c(p.Base)).Foreground(c(p.Text))
	fg := func(col string) lipgloss.Style { return base.Foreground(c(col)) }
	return styles{
		match:       fg(p.Yellow).Underline(true),
		dimSGR:      sgrColor(38, p.Dim),
		findSGR:     sgrColor(38, p.Yellow) + "\x1b[1;4m",
		findCurSGR:  sgrColor(38, p.Yellow) + "\x1b[1;4m" + sgrColor(48, p.Surface0),
		fgSGR:       sgrColor(38, p.Text),
		bgSGR:       sgrColor(48, p.Base),
		base:        base,
		text:        fg(p.Text),
		dim:         fg(p.Dim),
		label:       fg(p.Overlay),
		head:        fg(p.Subtext1).Bold(true),
		name:        fg(p.Blue).Background(c(p.Surface0)).Bold(true),
		chipOn:      fg(p.Text).Background(c(p.Surface1)).Bold(true),
		chipOff:     fg(p.Subtext0),
		chipShown:   fg(p.Text).Background(c(p.Surface0)),
		border:      fg(p.Surface1),
		focus:       fg(p.Blue),
		pathOn:      fg(p.Subtext1).Bold(true),
		pathOff:     fg(p.Overlay),
		cursor:      base.Background(c(p.Surface0)),
		pick:        base.Background(c(p.Pick)),
		pickSel:     base.Background(c(p.PickSel)),
		fresh:       base.Background(c(p.Fresh)),
		mark:        fg(p.Mauve),
		kindDir:     fg(p.Blue),
		kindLink:    fg(p.Mauve),
		kindExec:    fg(p.Green),
		kindArchive: fg(p.Peach),
		kindImage:   fg(p.Teal),
		arrow:       fg(p.Subtext0),
		track:       fg(p.Surface0),
		thumb:       fg(p.Overlay),
		info:        fg(p.Green),
		refusal:     fg(p.Yellow),
		failure:     fg(p.Red),
		logTitle:    fg(p.Subtext0).Bold(true),
		logMsg:      fg(p.Subtext1),
		jobName:     fg(p.Text).Bold(true),
		jobBar:      fg(p.Blue),
		jobStat:     fg(p.Subtext0),
		network:     fg(p.Peach),
		dimAll:      fg(p.Surface1),
		pop:         base,
		popTitle:    fg(p.Text).Bold(true),
		popPrompt:   fg(p.Blue),
		popText:     fg(p.Text),
		popNote:     fg(p.Overlay),
		popSel:      fg(p.Text).Background(c(p.Surface0)).Bold(true),
		popSelNote:  fg(p.Subtext0).Background(c(p.Surface0)),
	}
}
