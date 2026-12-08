package tui

import (
	"fmt"
	"log/slog"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/name"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// The log area opens, on a click, over the panes from where it stands, to
// read its records whole: each attribute on a line of its own, a value of
// several lines (the paths of a job, what a program wrote to stderr) a
// line each, and a long one folded. It takes the keys until it is closed,
// by esc or a click outside it, as a popup does, and a popup that opens
// closes it: one is open at a time.

// logOpenShare is the share of the rows between the header and the status
// line the open log takes. A constant: what fits a screen is not a matter
// of taste.
const logOpenShare = 0.75

// logIndent is where the attributes of a record start, under its message:
// past the time and the level.
const logIndent = 15

// logOpenRows is how many rows the open log takes, its frame included.
func (m *Model) logOpenRows() int {
	room := m.height - 2
	return max(min(int(float64(room)*logOpenShare), room), m.logHeight())
}

// openLog opens the log area with record rec at the top, or with the
// latest records when rec is negative. It does nothing where the log area
// is not drawn, or while a popup is open.
func (m *Model) openLog(rec int) {
	if m.logHeight() == 0 || m.pop != nil || m.set.Records == nil {
		return
	}
	m.logOpen = true
	lines, starts := m.logOpenLines(m.logTextWidth())
	room := m.logOpenRows() - 2
	if rec < 0 || rec >= len(starts) {
		m.logTop = max(len(lines)-room, 0)
	} else {
		m.logTop = max(0, min(starts[rec], len(lines)-room))
	}
	// Opened at the end, it follows the records that come.
	m.logFollow = m.logTop >= len(lines)-room
}

func (m *Model) closeLog() { m.logOpen = false }

// logKey reads a key while the log is open: esc closes it, the log key
// hides the log area, and the nav keys scroll it. Other keys do nothing.
func (m *Model) logKey(k string) tea.Cmd {
	if k == keymap.Back {
		m.closeLog()
		return nil
	}
	if m.km.Matches("toggle_log", k) {
		m.closeLog()
		m.toggleLog()
		return nil
	}
	s := m.logScroller()
	page := max(s.room-1, 1)
	for _, d := range []struct {
		action keymap.Action
		by     int
	}{{"up", -1}, {"down", 1}, {"page_up", -page}, {"page_down", page}, {"top", -1 << 30}, {"bottom", 1 << 30}} {
		if m.km.Matches(d.action, k) {
			s.set(s.first + d.by)
			return nil
		}
	}
	return nil
}

// logScroller is the open log as a scroller. At its end it follows the
// records that come.
func (m *Model) logScroller() scroller {
	lines, _ := m.logOpenLines(m.logTextWidth())
	room := m.logOpenRows() - 2
	total := len(lines)
	return scroller{first: m.logTop, room: room, total: total, set: func(first int) {
		m.logTop = max(0, min(first, total-room))
		m.logFollow = m.logTop >= total-room
	}}
}

// logTextWidth is the width of the text of the open log: inside its frame,
// a space at each side and the scrollbar.
func (m *Model) logTextWidth() int { return max(m.width-5, 1) }

// logRecordAt is the record shown on row y of the log area, -1 for none.
func (m *Model) logRecordAt(y int) int {
	if m.set.Records == nil {
		return -1
	}
	n := len(m.set.Records.All())
	at := max(n-m.logRows(), 0) + y - 1
	if y < 1 || at >= n {
		return -1
	}
	return at
}

// fail says on the status line that something went wrong, and keeps how
// many records the log had then: the failure's own, logged before it is
// said, is the last of them, and a click on the status line opens the log
// there.
func (m *Model) fail(text string) {
	m.line.Fail(m.now(), text)
	m.failRecs = 0
	if m.set.Records != nil {
		m.failRecs = m.set.Records.Added()
	}
}

// failRecord is the record of the failure the status line says, -1 when
// the log has none or no longer has it. A failure said without a record
// of its own, such as a directory that could not be read, leaves the last
// record before it, which is taken only when it tells of a trouble.
func (m *Model) failRecord() int {
	if m.set.Records == nil || m.failRecs == 0 {
		return -1
	}
	// Records keeps the latest; those added since the failure come after.
	since := m.set.Records.Added() - m.failRecs
	recs := m.set.Records.All()
	at := len(recs) - 1 - int(since)
	if at < 0 || recs[at].Level < slog.LevelWarn {
		return -1
	}
	return at
}

// logOpenLines are the lines of the open log, w cells wide, and the line
// each record starts on.
func (m *Model) logOpenLines(w int) (lines []line, starts []int) {
	if m.set.Records == nil {
		return nil, nil
	}
	for _, r := range m.set.Records.All() {
		starts = append(starts, len(lines))
		lines = append(lines, m.logRecordLines(r, w)...)
	}
	return lines, starts
}

// logRecordLines are the lines of record r in the open log, w cells wide:
// the time, the level and the message, then each attribute but the run's,
// its key in a column and its value on as many lines as it has.
func (m *Model) logRecordLines(r logging.Record, w int) []line {
	lines := []line{m.logHead(r)}
	keyW := 0
	for _, a := range r.Attrs {
		if a.Key != logging.KeyRun {
			keyW = max(keyW, ansi.StringWidth(a.Key))
		}
	}
	keyW += 2
	for _, a := range r.Attrs {
		if a.Key == logging.KeyRun {
			continue
		}
		valSt := m.st.logMsg
		if a.Key == logging.KeyStderr {
			valSt = m.st.label
		}
		for i, v := range m.logValues(a.Key, a.Value.String()) {
			k := ""
			if i == 0 {
				k = a.Key
			}
			runs := []styledText{{m.st.base, strings.Repeat(" ", logIndent)}, {m.st.label, k + strings.Repeat(" ", keyW-ansi.StringWidth(k))}, {valSt, v}}
			lines = append(lines, wrapRuns(runs, w, logIndent+keyW, m.st.base)...)
		}
	}
	return lines
}

// logHead is the time, the level and the message of a record.
func (m *Model) logHead(r logging.Record) line {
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
	return l
}

// logValues are the lines of the value v of attribute key, as the screen
// shows them: home as ~ in a path, a tab as spaces, nothing that the
// terminal would take as an escape.
func (m *Model) logValues(key, v string) []string {
	vs := strings.Split(v, "\n")
	for i, s := range vs {
		switch key {
		case logging.KeyDir, logging.KeyTo, logging.KeyPaths:
			s = tilde(s, m.set.Home)
		}
		vs[i] = name.Display(strings.ReplaceAll(s, "\t", "    "))
	}
	return vs
}

// drawLogOpen draws the open log, rows high and as wide as the screen,
// in the colors of what has the keys.
func (m *Model) drawLogOpen(rows int) []string {
	w := m.width
	inner, textW := w-2, m.logTextWidth()
	lines, _ := m.logOpenLines(textW)
	room := rows - 2
	if m.logFollow {
		m.logTop = len(lines) - room
	}
	m.logTop = max(0, min(m.logTop, len(lines)-room))
	out := make([]string, 0, rows)

	var top line
	title := " log "
	hint := " " + keymap.Back + " · click outside to close "
	top.add(m.st.focus, "╭")
	top.add(m.st.logTitle, title)
	if inner-len(title)-ansi.StringWidth(hint) < 1 {
		hint = ""
	}
	top.add(m.st.focus, strings.Repeat("─", max(inner-len(title)-ansi.StringWidth(hint), 0)))
	top.add(m.st.label, hint)
	top.add(m.st.focus, "╮")
	out = append(out, top.fill(m.st.base, w))

	for r := range room {
		var l line
		l.add(m.st.focus, "│")
		l.add(m.st.base, " ")
		if i := m.logTop + r; i < len(lines) {
			l.addLine(lines[i].cut(textW))
		}
		l.pad(m.st.base, 2+textW)
		l.add(m.st.base, " ")
		l.addLine(m.scrollCellOn(m.st.base, r, room, m.logTop, len(lines)))
		l.add(m.st.focus, "│")
		out = append(out, l.fill(m.st.base, w))
	}

	var bottom line
	pos := fmt.Sprintf(" %d/%d ", min(m.logTop+room, len(lines)), len(lines))
	bottom.add(m.st.focus, "╰"+strings.Repeat("─", max(inner-len(pos), 0)))
	bottom.add(m.st.label, pos)
	bottom.add(m.st.focus, "╯")
	out = append(out, bottom.fill(m.st.base, w))
	return out
}

// styledText is text drawn in a style.
type styledText struct {
	st   lipgloss.Style
	text string
}

// wrapRuns is runs folded into lines w cells wide, at spaces where it can:
// a word longer than a line is cut. Every line but the first starts
// indent cells in, in base.
func wrapRuns(runs []styledText, w, indent int, base lipgloss.Style) []line {
	var out []line
	var cur line
	brk := func() {
		out = append(out, cur)
		cur = line{}
		cur.add(base, strings.Repeat(" ", indent))
	}
	for _, r := range runs {
		for _, tok := range tokens(r.text) {
			tw := ansi.StringWidth(tok)
			switch {
			case cur.w+tw <= w:
				cur.add(r.st, tok)
			case strings.TrimSpace(tok) == "":
				brk()
			case cur.w > indent && tw <= w-indent:
				brk()
				cur.add(r.st, tok)
			default:
				for _, ch := range tok {
					s := string(ch)
					if cur.w+ansi.StringWidth(s) > w {
						brk()
					}
					cur.add(r.st, s)
				}
			}
		}
	}
	return append(out, cur)
}

// tokens is s split into runs of spaces and runs of other characters.
func tokens(s string) []string {
	var out []string
	start := 0
	for i := 1; i <= len(s); i++ {
		if i == len(s) || (s[i] == ' ') != (s[i-1] == ' ') {
			out = append(out, s[start:i])
			start = i
		}
	}
	return out
}
