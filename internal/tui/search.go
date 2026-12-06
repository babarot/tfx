package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/migemo"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// Searching moves the cursor of the active pane to the next name that has
// what is typed, as it is typed, from the row the search started on.
// Typed in romaji, it also finds the Japanese names read so, once the
// migemo dictionary is loaded. The query shows in the status line, with
// the terminal's cursor in it for an IME. enter keeps the cursor where it
// is, esc takes it back; the search_next key goes on to the next match
// after.

// searchState is a search being typed.
type searchState struct {
	in *input
	// from is the row the search started on, and where esc goes back to.
	from int
}

// migemoMsg is the migemo dictionary, loaded.
type migemoMsg struct {
	dict *migemo.Dict
	err  error
	took time.Duration
}

// loadMigemo loads the dictionary in a command: it takes a tenth of a
// second, and a search is plain until it is there.
func (m *Model) loadMigemo() tea.Cmd {
	load := m.set.Migemo
	if load == nil {
		return nil
	}
	return func() tea.Msg {
		start := time.Now()
		d, err := load()
		return migemoMsg{dict: d, err: err, took: time.Since(start)}
	}
}

func (m *Model) migemoLoaded(msg migemoMsg) {
	if msg.err != nil {
		m.log.Warn("cannot read the migemo dictionary", "err", msg.err.Error())
		m.line.Fail(m.now(), "cannot read the migemo dictionary: "+msg.err.Error())
		return
	}
	m.dict = msg.dict
	m.log.Info("migemo dictionary read", "readings", msg.dict.Len(), "ms", msg.took.Milliseconds())
}

// matcher is the matcher of query, kept while the query is the same.
func (m *Model) matcher(query string) *migemo.Matcher {
	if m.match == nil || m.matchQuery != query || m.matchDict != m.dict {
		m.match, m.matchQuery, m.matchDict = migemo.Compile(m.dict, query), query, m.dict
	}
	return m.match
}

// startSearch starts a search in the active pane.
func (m *Model) startSearch() {
	m.search = &searchState{in: newInput(""), from: m.panes[m.active].tab().cursor}
}

// searchKey takes a key while a search is typed.
func (m *Model) searchKey(msg tea.KeyPressMsg) tea.Cmd {
	s, p := m.search, m.panes[m.active].tab()
	k := msg.String()
	switch {
	case k == keymap.Back:
		p.moveTo(s.from)
		m.lastQuery = s.in.String()
		m.search = nil
		return nil
	case k == "enter":
		m.lastQuery = s.in.String()
		m.search = nil
		return nil
	case m.km.Matches("down", k) && !isText(k):
		m.findNext(s.in.String(), p.cursor+1)
		return nil
	}
	before := s.in.String()
	if s.in.edit(m.km, msg) && s.in.String() != before {
		m.findNext(s.in.String(), s.from)
	}
	return nil
}

// searchPaste takes pasted text into the query.
func (m *Model) searchPaste(text string) {
	s := m.search
	s.in.insert(text)
	m.findNext(s.in.String(), s.from)
}

// endSearch ends a search as enter does, keeping the cursor: a click, which
// may move to the other pane or into a directory, ends it.
func (m *Model) endSearch() {
	if m.search != nil {
		m.lastQuery = m.search.in.String()
		m.search = nil
	}
}

// isText says the key types a character, which goes to the query even
// when it is bound, as j is to down.
func isText(k string) bool { return ansi.StringWidth(k) == 1 && len([]rune(k)) == 1 || k == "space" }

// findNext moves the cursor to the first row from the row from on, going
// round, whose name has what query finds; it stays when none has. In a
// tree, the rows are those shown, the directories open among them.
func (m *Model) findNext(query string, from int) bool {
	p := m.panes[m.active].tab()
	rows := p.rows()
	if query == "" || len(rows) == 0 {
		return false
	}
	mt := m.matcher(query)
	// From the parent row, the search starts at the first entry.
	from = max(from, 0)
	for i := range rows {
		j := (from + i) % len(rows)
		if j < 0 {
			j += len(rows)
		}
		if !rows[j].gone && !rows[j].loading && mt.Match(rows[j].disp) {
			p.moveTo(j)
			return true
		}
	}
	return false
}

// searchNext goes on to the next match of the last search.
func (m *Model) searchNext() {
	if m.lastQuery == "" {
		m.line.Refuse(m.now(), "no search yet")
		return
	}
	if !m.findNext(m.lastQuery, m.panes[m.active].tab().cursor+1) {
		m.line.Refuse(m.now(), "nothing matches "+m.lastQuery)
	}
}

// matches says whether the row's name is found by the search being typed,
// to mark it.
func (m *Model) matches(r row) bool {
	if m.search == nil || m.search.in.empty() {
		return false
	}
	return m.matcher(m.search.in.String()).Match(r.disp)
}

// searchLine is the status line while a search is typed, and where the
// cursor goes in it.
func (m *Model) searchLine() (string, *tea.Cursor) {
	s := m.search
	var l line
	l.add(m.st.text.Bold(true), " /")
	room := max(m.width-12, 1)
	text, at := s.in.view(room)
	l.add(m.st.text, text)
	x := 2 + at
	if m.dict != nil && isASCIIQuery(s.in.String()) && !s.in.empty() {
		l.add(m.st.label, "  (migemo)")
	}
	return l.fill(m.st.base, m.width), tea.NewCursor(x, m.height-1)
}

func isASCIIQuery(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
