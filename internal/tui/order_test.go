package tui

import (
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// rowNames are the names of the rows the tab shown in pane i has, in
// order.
func rowNames(m *Model, i int) []string {
	var ns []string
	for _, r := range m.panes[i].tab().rows() {
		ns = append(ns, r.Name)
	}
	return ns
}

// hiddenFixture is a directory with hidden files, and files a stopped tfx
// left, whose names start with a dot too.
func hiddenFixture() []model.Entry {
	return []model.Entry{
		dir(".git"), dir("src"), file(".env", 10), file("main.go", 20),
		file(".tfx-tmp-r0-1", 30), file(".tfx-old-r0-2", 40),
	}
}

// The hidden files are hidden by default and shown by toggle_hidden, in
// the tab shown alone; the files a stopped tfx left are shown either way.
// A new tab starts as the settings say.
func TestToggleHidden(t *testing.T) {
	m, f := start(t, keymap.Default(), 100, 24)
	result(m, f, leftView, hiddenFixture()...)
	result(m, f, rightView, hiddenFixture()...)
	hidden := []string{"src", ".tfx-old-r0-2", ".tfx-tmp-r0-1", "main.go"}
	shown := []string{".git", "src", ".env", ".tfx-old-r0-2", ".tfx-tmp-r0-1", "main.go"}
	if got := rowNames(m, 0); !slices.Equal(got, hidden) {
		t.Fatalf("by default: %q, want %q", got, hidden)
	}
	if !strings.Contains(screen(m), "(left by tfx)") {
		t.Errorf("a file left is not marked:\n%s", screen(m))
	}
	press(m, ".")
	if got := rowNames(m, 0); !slices.Equal(got, shown) {
		t.Errorf("shown: %q, want %q", got, shown)
	}
	if got := rowNames(m, 1); !slices.Equal(got, hidden) {
		t.Errorf("the other pane: %q, want %q", got, hidden)
	}
	// A new tab starts with the settings', not the tab's, and the tab
	// left keeps its own.
	press(m, "t")
	result(m, f, leftView, hiddenFixture()...)
	if got := rowNames(m, 0); !slices.Equal(got, hidden) {
		t.Errorf("a new tab: %q, want %q", got, hidden)
	}
	press(m, "1")
	result(m, f, leftView, hiddenFixture()...)
	if got := rowNames(m, 0); !slices.Equal(got, shown) {
		t.Errorf("the first tab again: %q, want %q", got, shown)
	}
	// It is kept as the tab opens another directory.
	onto(t, m, "src")
	press(m, "enter")
	result(m, f, leftView, file(".hidden", 1), file("seen", 1))
	if got := rowNames(m, 0); !slices.Equal(got, []string{".hidden", "seen"}) {
		t.Errorf("in another directory: %q", got)
	}

	m, f = start(t, keymap.Default(), 100, 24, func(s *Settings) { s.ShowHidden = true })
	result(m, f, leftView, hiddenFixture()...)
	if got := rowNames(m, 0); !slices.Equal(got, shown) {
		t.Errorf("show_hidden: %q, want %q", got, shown)
	}
}

// Hiding the hidden files takes away their marks, so that nothing not
// shown is acted on; the cursor stays on its file, or where it was when
// its file is hidden.
func TestHidingDropsMarks(t *testing.T) {
	m, f := start(t, keymap.Default(), 100, 24, func(s *Settings) { s.ShowHidden = true })
	result(m, f, leftView, hiddenFixture()...)
	result(m, f, rightView, hiddenFixture()...)
	onto(t, m, ".env")
	press(m, "space") // marks .env, onto .tfx-old-r0-2
	press(m, "space") // a file left is never hidden
	onto(t, m, "main.go")
	press(m, "space")
	onto(t, m, ".git")
	press(m, "space")
	if n := len(m.panes[0].tab().marks); n != 4 {
		t.Fatalf("%d marked", n)
	}
	onto(t, m, "main.go")
	press(m, ".")
	p := m.panes[0].tab()
	if hasMark(p, ".env") || hasMark(p, ".git") || !hasMark(p, "main.go") || !hasMark(p, ".tfx-old-r0-2") {
		t.Errorf("marks after hiding: %v", p.marks)
	}
	if !strings.Contains(screen(m), "unmarked 2 files among them") {
		t.Errorf("not said:\n%s", screen(m))
	}
	if cursorName(m, 0) != "main.go" {
		t.Errorf("the cursor is on %q", cursorName(m, 0))
	}
	// A listing that comes keeps them hidden, and unmarked.
	result(m, f, leftView, hiddenFixture()...)
	if hasMark(p, ".env") || len(p.marks) != 2 {
		t.Errorf("marks after a listing: %v", p.marks)
	}
	// A cursor on a file hidden stays where it was.
	press(m, ".")
	onto(t, m, ".env")
	at := p.cursor
	press(m, ".")
	if p.cursor != at || cursorName(m, 0) != ".tfx-tmp-r0-1" {
		t.Errorf("the cursor went to row %d, %q", p.cursor, cursorName(m, 0))
	}
}

// sortFixture has a directory and files that each order puts otherwise.
func sortFixture() []model.Entry {
	at := func(e model.Entry, ago time.Duration) model.Entry { e.ModTime = clock.Add(-ago); return e }
	return []model.Entry{
		at(dir("lib"), 5*time.Hour), at(dir("Apps"), time.Minute),
		at(file("b.txt", 300), 3*time.Hour), at(file("a.md", 10), time.Hour),
		at(file("c.go", 300), 2*time.Hour), at(file("Makefile", 5000), 4*time.Hour),
		at(file("d.TXT", 1), 6*time.Hour),
	}
}

// Each order, turned around, and with the directories among the files.
// Rows the same by an order go by name.
func TestArrange(t *testing.T) {
	rs := rowsOf(sortFixture())
	for _, tt := range []struct {
		s    Sort
		want []string
	}{
		{DefaultSort, []string{"Apps", "lib", "a.md", "b.txt", "c.go", "d.TXT", "Makefile"}},
		{Sort{By: SortModified, DirsFirst: true}, []string{"Apps", "lib", "a.md", "c.go", "b.txt", "Makefile", "d.TXT"}},
		{Sort{By: SortSize, DirsFirst: true}, []string{"Apps", "lib", "Makefile", "b.txt", "c.go", "a.md", "d.TXT"}},
		{Sort{By: SortExtension, DirsFirst: true}, []string{"Apps", "lib", "Makefile", "c.go", "a.md", "b.txt", "d.TXT"}},
		{Sort{By: SortName, Reverse: true, DirsFirst: true}, []string{"lib", "Apps", "Makefile", "d.TXT", "c.go", "b.txt", "a.md"}},
		{Sort{By: SortModified, Reverse: true, DirsFirst: true}, []string{"lib", "Apps", "d.TXT", "Makefile", "b.txt", "c.go", "a.md"}},
		{Sort{By: SortSize, Reverse: true, DirsFirst: true}, []string{"lib", "Apps", "d.TXT", "a.md", "c.go", "b.txt", "Makefile"}},
		{Sort{By: SortName}, []string{"a.md", "Apps", "b.txt", "c.go", "d.TXT", "lib", "Makefile"}},
		{Sort{By: SortModified}, []string{"Apps", "a.md", "c.go", "b.txt", "Makefile", "lib", "d.TXT"}},
	} {
		var got []string
		for _, r := range arrange(rs, tt.s, true) {
			got = append(got, r.Name)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%+v: %q, want %q", tt.s, got, tt.want)
		}
	}
	if extension(".profile") != "" || extension(".config.toml") != "toml" || extension("A.TAR.GZ") != "gz" || extension("Makefile") != "" {
		t.Error("extension")
	}
}

// s opens the orders to choose from; choosing one, turning it around, or
// the directories first or not lists the rows again with the cursor on
// the same file, in the tab shown alone.
func TestSortPopup(t *testing.T) {
	m, f := start(t, keymap.Default(), 100, 24)
	result(m, f, leftView, sortFixture()...)
	result(m, f, rightView, sortFixture()...)
	onto(t, m, "Makefile")
	press(m, "s")
	if _, ok := m.pop.(*sortPopup); !ok {
		t.Fatalf("no sort popup:\n%s", screen(m))
	}
	for _, want := range []string{"modified (newest first)", "size (largest first)", "reverse", "off", "directories first", "●"} {
		if !strings.Contains(screen(m), want) {
			t.Errorf("%q is not in the popup:\n%s", want, screen(m))
		}
	}
	press(m, "j", "j", "enter") // size
	if m.pop != nil {
		t.Fatal("the popup stays open")
	}
	want := []string{"Apps", "lib", "Makefile", "b.txt", "c.go", "a.md", "d.TXT"}
	if got := rowNames(m, 0); !slices.Equal(got, want) {
		t.Errorf("by size: %q, want %q", got, want)
	}
	if cursorName(m, 0) != "Makefile" || m.panes[0].tab().cursor != 2 {
		t.Errorf("the cursor is on %q, row %d", cursorName(m, 0), m.panes[0].tab().cursor)
	}
	if !strings.Contains(screen(m), "sorted by size") {
		t.Errorf("not said:\n%s", screen(m))
	}
	if got := rowNames(m, 1); got[2] != "a.md" {
		t.Errorf("the other pane is sorted too: %q", got)
	}
	// The popup opens on the order chosen; reverse turns it around.
	press(m, "s")
	if s, ok := m.pop.(*sortPopup); !ok || s.sel != 2 {
		t.Errorf("the popup opens on item %+v", m.pop)
	}
	press(m, "j", "j", "enter")
	want = []string{"lib", "Apps", "d.TXT", "a.md", "c.go", "b.txt", "Makefile"}
	if got := rowNames(m, 0); !slices.Equal(got, want) {
		t.Errorf("reversed: %q, want %q", got, want)
	}
	if cursorName(m, 0) != "Makefile" {
		t.Errorf("the cursor is on %q", cursorName(m, 0))
	}
	// Directories among the files.
	press(m, "s", "G", "enter")
	want = []string{"lib", "Apps", "d.TXT", "a.md", "c.go", "b.txt", "Makefile"}
	if got := rowNames(m, 0); !slices.Equal(got, want) {
		t.Errorf("directories among the files: %q, want %q", got, want)
	}
	// A listing that comes keeps the order.
	result(m, f, leftView, sortFixture()...)
	if got := rowNames(m, 0); !slices.Equal(got, want) {
		t.Errorf("after a listing: %q, want %q", got, want)
	}
	// The parent row keeps the cursor.
	press(m, "g", "s", "enter")
	if p := m.panes[0].tab(); p.cursor != -1 {
		t.Errorf("the cursor left the parent row for row %d", p.cursor)
	}
}

// A new tab starts in the order the settings say.
func TestSortSetting(t *testing.T) {
	m, f := start(t, keymap.Default(), 100, 24, func(s *Settings) { s.Sort = Sort{By: SortModified, Reverse: true} })
	result(m, f, leftView, sortFixture()...)
	want := []string{"d.TXT", "lib", "Makefile", "b.txt", "c.go", "a.md", "Apps"}
	if got := rowNames(m, 0); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// The bottom edge of a pane says how its tab lists where that is not
// tfx's default, whatever the settings: nothing by default.
func TestOrderLabel(t *testing.T) {
	for _, tt := range []struct {
		s      Sort
		hidden bool
		want   string
	}{
		{DefaultSort, false, ""},
		{Sort{By: SortModified, DirsFirst: true}, false, "modified ↓"},
		{Sort{By: SortName, Reverse: true, DirsFirst: true}, false, "name ↑"},
		{Sort{By: SortSize, Reverse: true}, true, "size ↑ · dirs mixed · hidden shown"},
		{Sort{By: SortName}, false, "dirs mixed"},
		{DefaultSort, true, "hidden shown"},
	} {
		if got := orderLabel(&tab{sort: tt.s, showHidden: tt.hidden}); got != tt.want {
			t.Errorf("%+v, hidden %v: %q, want %q", tt.s, tt.hidden, got, tt.want)
		}
	}

	m, f := start(t, keymap.Default(), 100, 24, func(s *Settings) { s.Sort = Sort{By: SortModified, DirsFirst: true} })
	result(m, f, leftView, sortFixture()...)
	result(m, f, rightView, sortFixture()...)
	press(m, ".")
	var bottom string
	for _, l := range plainLines(m) {
		if strings.HasPrefix(l, "╰") {
			bottom = l
			break
		}
	}
	if !strings.HasPrefix(bottom, "╰ modified ↓ · hidden shown ─") || !strings.Contains(bottom, " 1/7 ╯") {
		t.Errorf("the bottom edge: %q", bottom)
	}
	// The other pane lists hidden files as by default, but not in the
	// default order.
	if right := bottom[strings.Index(bottom, "╯")+len("╯"):]; !strings.HasPrefix(right, "╰ modified ↓ ─") {
		t.Errorf("the other pane's bottom edge: %q", right)
	}
	// A pane too narrow for both keeps the count.
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	for _, l := range plainLines(m) {
		if strings.HasPrefix(l, "╰") && strings.Contains(l, "hidden shown") {
			t.Errorf("the label does not fit: %q", l)
		}
	}
}

// The log area shows as many records as the settings say, or its share of
// the screen; with 0 it starts hidden, and toggle_log shows and hides it.
func TestLogRows(t *testing.T) {
	recs := logging.NewRecords(20, func() time.Time { return clock })
	log := slog.New(recs.Handler(slog.LevelDebug))
	for i := range 10 {
		log.Info("read", "n", i)
	}
	shows := func(m *Model, n int) bool { return strings.Contains(screen(m), "n="+string(rune('0'+n))) }
	logTop := func(m *Model) bool { return strings.Contains(screen(m), "╭ log ") }

	m, _ := loaded(t, func(s *Settings) { s.Records = recs; s.LogRows = 6 })
	if !shows(m, 4) || shows(m, 3) || m.logHeight() != 8 {
		t.Errorf("6 rows, height %d:\n%s", m.logHeight(), screen(m))
	}
	press(m, "ctrl+l")
	if logTop(m) || m.logHeight() != 0 || m.bodyHeight() != 24-2 {
		t.Errorf("hidden, body %d:\n%s", m.bodyHeight(), screen(m))
	}
	press(m, "ctrl+l")
	if !logTop(m) || !shows(m, 4) {
		t.Errorf("shown again:\n%s", screen(m))
	}

	m, _ = loaded(t, func(s *Settings) { s.Records = recs; s.LogRows = 0 })
	if logTop(m) || m.logHeight() != 0 {
		t.Errorf("0 rows:\n%s", screen(m))
	}
	press(m, "ctrl+l")
	if !logTop(m) || m.logHeight() != minLogRows+2 || !shows(m, 9) || shows(m, 5) {
		t.Errorf("0 rows, shown:\n%s", screen(m))
	}

	// With none set, it takes its share of the screen: more records on a
	// taller one, and never fewer than minLogRows.
	m, _ = loaded(t, func(s *Settings) { s.Records = recs; s.LogRows = LogRowsShare })
	if m.logHeight() != minLogRows+2 {
		t.Errorf("share at 24 rows: height %d", m.logHeight())
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 62})
	if m.logHeight() != 12 || !shows(m, 0) {
		t.Errorf("share at 62 rows: height %d:\n%s", m.logHeight(), screen(m))
	}

	// A short terminal shows none, and says so when asked for it.
	m, _ = loaded(t, func(s *Settings) { s.Records = recs; s.LogRows = 0 })
	m.Update(tea.WindowSizeMsg{Width: 100, Height: logMinHeight - 1})
	press(m, "ctrl+l")
	if logTop(m) || !strings.Contains(screen(m), "the log area shows on a terminal of 20 rows or more") {
		t.Errorf("a short terminal:\n%s", screen(m))
	}
}

// In an order by size or time, a cursor not moved yet follows its file
// as the sizes and times come or change, since rows move then; in an
// order by name it keeps its row, as before.
func TestUntouchedCursorFollowsItsFile(t *testing.T) {
	for _, by := range []string{SortModified, SortSize} {
		t.Run(by, func(t *testing.T) {
			m, f := start(t, keymap.Default(), 100, 24, func(s *Settings) { s.Sort = Sort{By: by, DirsFirst: true} })
			es := []model.Entry{file("a", 1), file("b", 2), file("c", 3)}
			for i := range es {
				es[i].ModTime = clock.Add(-time.Duration(3-i) * time.Hour)
			}
			// Names alone: no size nor time, so they go by name.
			partial(m, f, leftView, es...)
			if got := rowNames(m, 0); !slices.Equal(got, []string{"a", "b", "c"}) || cursorName(m, 0) != "a" {
				t.Fatalf("names alone: %q, cursor on %q", got, cursorName(m, 0))
			}
			// The whole listing: c is the newest and the largest.
			result(m, f, leftView, es...)
			if got := rowNames(m, 0); !slices.Equal(got, []string{"c", "b", "a"}) {
				t.Fatalf("the whole listing: %q", got)
			}
			if cursorName(m, 0) != "a" || m.panes[0].tab().touched {
				t.Errorf("after the whole listing the cursor is on %q", cursorName(m, 0))
			}
			// A poll sees a grow past the others and come out newest.
			es[0].Size, es[0].ModTime = 100, clock
			result(m, f, leftView, es...)
			if got := rowNames(m, 0); !slices.Equal(got, []string{"a", "c", "b"}) || cursorName(m, 0) != "a" {
				t.Errorf("after a poll: %q, cursor on %q", got, cursorName(m, 0))
			}
		})
	}
	// By name, a listing that adds a row above keeps the row, not the
	// file, until the cursor is moved.
	m, f := start(t, keymap.Default(), 100, 24)
	partial(m, f, leftView, file("b", 1), file("c", 1))
	result(m, f, leftView, file("a", 1), file("b", 1), file("c", 1))
	if p := m.panes[0].tab(); p.cursor != 0 || cursorName(m, 0) != "a" {
		t.Errorf("by name the cursor is on row %d, %q", p.cursor, cursorName(m, 0))
	}
}

// A file gone from under an untouched cursor in an order by time stays as
// a gone row with the cursor on it when the order is changed to one by
// name: the cursor does not move to another file.
func TestGoneRowStaysWhenTheOrderChanges(t *testing.T) {
	m, f := start(t, keymap.Default(), 100, 24, func(s *Settings) { s.Sort = Sort{By: SortModified, DirsFirst: true} })
	es := []model.Entry{file("a", 1), file("b", 2), file("c", 3)}
	for i := range es {
		es[i].ModTime = clock.Add(-time.Duration(3-i) * time.Hour)
	}
	result(m, f, leftView, es...)
	if cursorName(m, 0) != "c" {
		t.Fatalf("the cursor is on %q", cursorName(m, 0))
	}
	// c goes away: it stays as a gone row under the cursor.
	result(m, f, leftView, es[0], es[1])
	p := m.panes[0].tab()
	if p.gone == nil || p.gone.Name != "c" {
		t.Fatalf("no gone row for c: %+v", p.gone)
	}
	// Sorting by name, then a listing that changed, keeps the gone row.
	p.sort.By = SortName
	p.rearrange()
	result(m, f, leftView, es[0], es[1], file("d", 4))
	if p.gone == nil || p.gone.Name != "c" || p.cursor != p.goneAt {
		t.Errorf("after sorting by name the gone row is %+v and the cursor on row %d", p.gone, p.cursor)
	}
	if r, ok := p.current(); !ok || !r.gone || r.Name != "c" {
		t.Errorf("the cursor is on %+v, not the gone row of c", r)
	}
}
