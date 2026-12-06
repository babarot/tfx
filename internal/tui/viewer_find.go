package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/tui/keymap"
)

// Searching the viewer's text takes what is typed in a popup, so that a
// question of a job waits for it as for any popup (ADR-013). The matcher is
// the pane search's: typed in romaji, it finds Japanese text too once the
// migemo dictionary is loaded. n and N go from match to match, round the
// file; the match the viewer stands on is marked apart from the others.

// findPopup asks what to search the viewer's text for.
type findPopup struct{ text *input }

func (p *findPopup) spec(m *Model) popupSpec {
	return popupSpec{
		title: "search in " + m.view.title, wide: true, text: p.text,
		accept: func() tea.Cmd {
			m.closePopup()
			m.searchViewer(p.text.String())
			return nil
		},
		acceptWords: "search",
	}
}

// gotoPopup asks which line of the viewer's text to go to.
type gotoPopup struct {
	text   *input
	note   string
	failed bool
}

func (p *gotoPopup) spec(m *Model) popupSpec {
	n := 0
	if t := m.layout(m.view); t != nil {
		n = t.real
	}
	return popupSpec{
		title: fmt.Sprintf("go to line (1-%d)", n), text: p.text, note: p.note, failed: p.failed,
		accept: func() tea.Cmd {
			to, err := strconv.Atoi(strings.TrimSpace(p.text.String()))
			if err != nil {
				p.note, p.failed = "not a line number", true
				return nil
			}
			m.closePopup()
			m.gotoLine(to)
			return nil
		},
		acceptWords: "go",
	}
}

// gotoLine puts line n (from 1) at the top of the viewer; a line the file
// does not have is the nearest it has.
func (m *Model) gotoLine(n int) {
	v := m.view
	t := m.layout(v)
	if v == nil || t == nil {
		return
	}
	to := max(1, min(n, t.real))
	if to != n {
		m.line.Say(m.now(), fmt.Sprintf("the file has %s: went to line %d", plural(t.real, "line"), to))
	}
	v.top = max(0, min(t.rowOf(to-1), len(t.rows)-m.viewerRoom()))
}

// searchViewer searches for query from the line at the top of the screen,
// and goes to the first match. An empty query ends the search: the
// matches are no more marked.
func (m *Model) searchViewer(query string) {
	v := m.view
	v.query, v.hit = query, false
	if query == "" {
		return
	}
	m.findStep("find", 1)
}

// findStep goes to the next match, or with d below 0 the previous, from
// the one the viewer stands on, or from the top of the screen. It goes
// round the file, and says so.
func (m *Model) findStep(a keymap.Action, d int) {
	v := m.view
	t := m.viewerText(a)
	if t == nil {
		return
	}
	if v.query == "" {
		m.line.Refuse(m.now(), m.km.Help(a)+": no search yet")
		return
	}
	line, k := v.hitLine, v.hitK
	if !v.hit {
		line, k = t.rowLine(v.top), -1
		if d < 0 {
			k = 0
		}
	}
	n := t.real
	if d > 0 {
		if sp := m.marksOf(v, t, line); k+1 < len(sp) {
			m.standOn(v, t, line, k+1)
			return
		}
		for i := 1; i <= n; i++ {
			l := (line + i) % n
			if sp := m.marksOf(v, t, l); len(sp) > 0 {
				m.standOn(v, t, l, 0)
				if line+i >= n {
					m.line.Say(m.now(), "search wrapped to the top")
				}
				return
			}
		}
	} else {
		if sp := m.marksOf(v, t, line); k-1 >= 0 && k-1 < len(sp) {
			m.standOn(v, t, line, k-1)
			return
		}
		for i := 1; i <= n; i++ {
			l := ((line-i)%n + n) % n
			if sp := m.marksOf(v, t, l); len(sp) > 0 {
				m.standOn(v, t, l, len(sp)-1)
				if line-i < 0 {
					m.line.Say(m.now(), "search wrapped to the bottom")
				}
				return
			}
		}
	}
	v.hit = false
	m.line.Refuse(m.now(), "nothing matches "+v.query)
}

// standOn marks the k-th match of line as the one the viewer stands on, and
// scrolls so that it shows.
func (m *Model) standOn(v *viewState, t *viewText, line, k int) {
	v.hit, v.hitLine, v.hitK = true, line, k
	ms := m.marksOf(v, t, line)
	if k >= len(ms) {
		v.hit = false
		return
	}
	start, end := ms[k].from, ms[k].to
	room := m.viewerRoom()
	row := t.rowOf(line)
	if m.wrap {
		row = t.rowAtCol(line, start)
	} else {
		switch {
		case end <= t.width:
			v.left = 0
		case start < v.left || end > v.left+t.width:
			v.left = max(0, min(start-t.width/4, t.maxWidth-t.width))
		}
	}
	if row < v.top || row >= v.top+room {
		v.top = max(0, min(row-3, len(t.rows)-room))
	}
}
