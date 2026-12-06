package tui

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/migemo"
	"github.com/babarot/tfx/internal/preview"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// viewText is the viewer's text laid out for the width it is drawn in:
// each line plain, as the matches are looked for in it, and the rows the
// lines take, one each or, with wrapping, as many as fit the width. It is
// made once for a read of the file and a width, never while it is drawn
// again.
type viewText struct {
	of *shown
	// lines are the lines as shown, with the note that they are only the
	// head of the file when they are; real is how many are the file's.
	lines []string
	real  int
	// plain are the lines without their escapes, width the cells of each,
	// and maxWidth the most.
	plain    []string
	widths   []int
	maxWidth int
	// width is the cells a row of text has, with wrapped the layout of
	// rows for it.
	width   int
	wrapped bool
	gutter  int
	rows    []viewRow
	// marks are the matches of markQuery (found with markDict) in each
	// line, by line, found once for a line as they are asked for.
	marks     map[int][]mark
	markQuery string
	markDict  *migemo.Dict
}

// viewRow is a row of the text: the line it is of, and the cells of that
// line it shows, from from up to but not including to.
type viewRow struct {
	line, from, to int
}

// viewerText is the viewer's text for the action a, which works on it, or
// nil: while the file is read, quietly, and else with why on the status
// line, when the viewer shows none (an image, an empty file, a file that
// could not be read).
func (m *Model) viewerText(a keymap.Action) *viewText {
	t := m.layout(m.view)
	if t == nil && m.view.cur != nil {
		m.line.Refuse(m.now(), m.km.Help(a)+": this file has no text")
	}
	return t
}

// layout is the viewer's text laid out for the screen as it is now, or nil
// when the viewer shows no text.
func (m *Model) layout(v *viewState) *viewText {
	s := v.cur
	if s == nil || s.err != nil || len(s.lines) == 0 || (s.kind != preview.KindText && s.kind != preview.KindBinary) {
		return nil
	}
	t := v.text
	if t == nil || t.of != s {
		lines := m.shownLines(s)
		t = &viewText{of: s, lines: lines, real: len(s.lines), plain: make([]string, len(lines)), widths: make([]int, len(lines)), width: -1}
		for i, l := range lines {
			t.plain[i] = ansi.Strip(l)
			t.widths[i] = ansi.StringWidth(t.plain[i])
			t.maxWidth = max(t.maxWidth, t.widths[i])
		}
		v.text = t
	}
	gutter := 0
	if m.numbers {
		gutter = len(strconv.Itoa(t.real)) + 1
	}
	width := max(m.width-3-gutter, 1)
	if t.width == width && t.wrapped == m.wrap && t.gutter == gutter {
		return t
	}
	t.width, t.wrapped, t.gutter = width, m.wrap, gutter
	t.rows = t.rows[:0]
	for i, w := range t.widths {
		if !m.wrap || w <= width {
			t.rows = append(t.rows, viewRow{line: i, from: 0, to: -1})
			continue
		}
		start := 0
		for _, b := range breaks(t.plain[i], width) {
			t.rows = append(t.rows, viewRow{line: i, from: start, to: b})
			start = b
		}
		t.rows = append(t.rows, viewRow{line: i, from: start, to: -1})
	}
	return t
}

// breaks are the cells a line of plain text is folded at, so that no row
// is wider than w: a wide character that does not fit goes to the next
// row, and a row has at least one character.
func breaks(plain string, w int) []int {
	var at []int
	col, rowStart := 0, 0
	for _, r := range plain {
		cw := runeWidth(r)
		if cw == 0 {
			continue
		}
		if col+cw-rowStart > w && col > rowStart {
			at = append(at, col)
			rowStart = col
		}
		col += cw
	}
	return at
}

// runeWidth is how many cells r takes.
func runeWidth(r rune) int {
	if r >= 0x20 && r < 0x7f {
		return 1
	}
	return ansi.StringWidth(string(r))
}

// rowLine is the line row i is of, kept in the rows there are.
func (t *viewText) rowLine(i int) int {
	if len(t.rows) == 0 {
		return 0
	}
	return t.rows[max(0, min(i, len(t.rows)-1))].line
}

// rowOf is the first row of line.
func (t *viewText) rowOf(line int) int {
	lo, hi := 0, len(t.rows)
	for lo < hi {
		mid := (lo + hi) / 2
		if t.rows[mid].line < line {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return min(lo, max(len(t.rows)-1, 0))
}

// rowAtCol is the row of line that has the cell col.
func (t *viewText) rowAtCol(line, col int) int {
	i := t.rowOf(line)
	for ; i+1 < len(t.rows) && t.rows[i+1].line == line && t.rows[i].to >= 0 && t.rows[i].to <= col; i++ {
	}
	return i
}

// viewerRow draws row n of the viewer's text: its line number if the
// numbers are shown, then the cells of the line it has, with what a
// search finds marked.
func (m *Model) viewerRow(v *viewState, t *viewText, n int) string {
	r := t.rows[n]
	from, to := r.from, r.to
	if !m.wrap {
		from = v.left
	}
	if to < 0 {
		to = from + t.width
	}
	var b strings.Builder
	if t.gutter > 0 {
		b.WriteString(m.st.dimSGR)
		if r.line >= t.real {
			// The note under the lines is not a line of the file.
			b.WriteString(strings.Repeat(" ", t.gutter))
		} else if r.from == 0 {
			b.WriteString(strings.Repeat(" ", t.gutter-1-len(strconv.Itoa(r.line+1))) + strconv.Itoa(r.line+1) + " ")
		} else {
			b.WriteString(strings.Repeat(" ", t.gutter))
		}
		b.WriteString("\x1b[39m")
	}
	marks := m.marksOf(v, t, r.line)
	if v.hit && v.hitLine == r.line && v.hitK < len(marks) {
		marks = slices.Clone(marks)
		marks[v.hitK].cur = true
	}
	b.WriteString(m.cutStyled(t.lines[r.line], from, to, marks))
	return b.String()
}

// mark is cells of a line a search found: from up to but not including to,
// and whether it is the match the viewer stands on.
type mark struct {
	from, to int
	cur      bool
}

// marksOf are the matches of the search in line, in cells counted as
// cutStyled counts them. They are found once for a line and a search.
func (m *Model) marksOf(v *viewState, t *viewText, line int) []mark {
	if v.query == "" || line >= t.real {
		return nil
	}
	if t.marks == nil || t.markQuery != v.query || t.markDict != m.dict {
		t.marks, t.markQuery, t.markDict = map[int][]mark{}, v.query, m.dict
	}
	if ms, ok := t.marks[line]; ok {
		return ms
	}
	plain := t.plain[line]
	var ms []mark
	col, at := 0, 0
	// advance counts the cells up to byte offset b, from where it was.
	advance := func(b int) int {
		for _, r := range plain[at:b] {
			col += runeWidth(r)
		}
		at = b
		return col
	}
	for _, sp := range m.matcher(v.query).Find(plain) {
		from := advance(sp[0])
		ms = append(ms, mark{from: from, to: advance(sp[1])})
	}
	t.marks[line] = ms
	return ms
}

// cutStyled is the cells of s from from up to but not including to, with
// the colors s has there: the escapes before them are kept, so a row that
// starts inside a colored word is colored. A wide character cut by the
// edge on the left is a space, and on the right is left out. Marked cells
// take the colors of a match, and the colors of s after them.
func (m *Model) cutStyled(s string, from, to int, marks []mark) string {
	var out strings.Builder
	// state is the escapes in force at the point read, kept short by
	// dropping them where the colors are all reset.
	state := ""
	started, mi, curMark, col := false, 0, -1, 0
	closeMark := func() {
		out.WriteString("\x1b[22;23;24m\x1b[39m\x1b[49m" + state)
		curMark = -1
	}
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			j := i + 1
			if j < len(s) && s[j] == '[' {
				for j++; j < len(s) && (s[j] < 0x40 || s[j] > 0x7e); j++ {
				}
				if j < len(s) && s[j] == 'm' {
					seq := s[i : j+1]
					switch seq {
					case "\x1b[m", "\x1b[0m", "\x1b[39;23m":
						state = ""
					default:
						state += seq
					}
					if started && curMark < 0 {
						out.WriteString(seq)
					}
				}
			}
			i = max(j+1, i+1)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		w := runeWidth(r)
		if w == 0 {
			if started {
				out.WriteRune(r)
			}
			continue
		}
		c := col
		col += w
		if col <= from {
			continue
		}
		if col > to {
			break
		}
		if !started {
			started = true
			out.WriteString(state)
		}
		for mi < len(marks) && marks[mi].to <= c {
			mi++
		}
		at := -1
		if mi < len(marks) && marks[mi].from <= c {
			at = mi
		}
		if at != curMark {
			if curMark >= 0 {
				closeMark()
			}
			if at >= 0 {
				if marks[at].cur {
					out.WriteString(m.st.findCurSGR)
				} else {
					out.WriteString(m.st.findSGR)
				}
				curMark = at
			}
		}
		if c < from {
			out.WriteString(strings.Repeat(" ", col-from))
			continue
		}
		out.WriteRune(r)
	}
	if curMark >= 0 {
		closeMark()
	}
	return out.String()
}
