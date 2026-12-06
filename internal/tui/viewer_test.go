package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/migemo"
)

const viewedPath = "/home/me/src/tfx/notes.txt"

// openText opens the viewer on a file of text.
func openText(t *testing.T, m *Model, f *fakeEngine, name, text string, opts ...func(*Model)) {
	t.Helper()
	path := "/home/me/src/tfx/" + name
	f.files = map[string][]byte{path: []byte(text)}
	run(m, m.openViewer(path, int64(len(text)), false))
	settle(m)
	if m.view == nil || m.view.cur == nil {
		t.Fatalf("not viewed:\n%s", screen(m))
	}
}

// numbered is n lines; those in at have word in them.
func numbered(n int, word string, at ...int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "line %d", i+1)
		if slices.Contains(at, i+1) {
			b.WriteString(" has " + word)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// topLine is the line at the top of the viewer, from 1.
func topLine(m *Model) int {
	return m.layout(m.view).rowLine(m.view.top) + 1
}

// enterText types text into the popup open, and presses enter.
func enterText(m *Model, text string) {
	for _, r := range text {
		if r == ' ' {
			press(m, "space")
			continue
		}
		press(m, string(r))
	}
	press(m, "enter")
}

// rawRows is the screen as it is drawn, a string a row.
func rawRows(m *Model) []string { return strings.Split(m.render(), "\n") }

// rowCells is the screen drawn, a row of cells with their colors each.
func rowCells(t *testing.T, m *Model) [][]cell {
	t.Helper()
	var rows [][]cell
	for _, l := range rawRows(m) {
		var row []cell
		var cur cellStyle
		var state byte
		p := ansi.NewParser()
		for len(l) > 0 {
			seq, width, n, ns := ansi.DecodeSequence(l, state, p)
			state, l = ns, l[n:]
			switch {
			case seq[0] == ansi.ESC:
				applySGR(t, &cur, p.Params())
			case width > 0:
				row = append(row, cell{text: seq, style: cur})
				for range width - 1 {
					row = append(row, cell{style: cur})
				}
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// text is the characters of cells.
func text(cs []cell) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteString(c.text)
	}
	return b.String()
}

// found says the cell is drawn as a match, and as the one stood on.
func (m *Model) found(c cell) (found, cur bool) {
	p := m.palette()
	found = c.style.underline && c.style.bold && strings.EqualFold(c.style.fg, p.Yellow)
	return found, found && strings.EqualFold(c.style.bg, p.Surface0)
}

// marked is the text of the cells of cs drawn as a match.
func (m *Model) marked(cs []cell, cur bool) string {
	var b strings.Builder
	for _, c := range cs {
		if f, isCur := m.found(c); f && isCur == cur {
			b.WriteString(c.text)
		}
	}
	return b.String()
}

// / asks in a popup and goes to the first match from the top; n and N go
// from match to match round the file, and a search that finds nothing
// says so.
func TestViewerSearch(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "notes.txt", numbered(100, "beta", 5, 40, 80))
	press(m, "/")
	if _, ok := m.pop.(*findPopup); !ok {
		t.Fatalf("no search box: %T", m.pop)
	}
	enterText(m, "beta")
	if m.pop != nil || topLine(m) > 5 || topLine(m) < 1 || !strings.Contains(screen(m), "line 5 has beta") {
		t.Fatalf("not at the first match (top %d):\n%s", topLine(m), screen(m))
	}
	if m.view.hitLine != 4 {
		t.Errorf("stands on line %d", m.view.hitLine+1)
	}
	press(m, "n")
	if m.view.hitLine != 39 || !strings.Contains(screen(m), "line 40 has beta") {
		t.Errorf("n: line %d\n%s", m.view.hitLine+1, screen(m))
	}
	press(m, "n", "n")
	if m.view.hitLine != 4 || !strings.Contains(screen(m), "search wrapped to the top") {
		t.Errorf("n at the last: line %d\n%s", m.view.hitLine+1, screen(m))
	}
	press(m, "N")
	if m.view.hitLine != 79 || !strings.Contains(screen(m), "search wrapped to the bottom") {
		t.Errorf("N at the first: line %d\n%s", m.view.hitLine+1, screen(m))
	}
	press(m, "N")
	if m.view.hitLine != 39 {
		t.Errorf("N: line %d", m.view.hitLine+1)
	}
	// No match: said, and the view stays.
	top := m.view.top
	press(m, "/")
	enterText(m, "zzz")
	if !strings.Contains(screen(m), "nothing matches zzz") || m.view.top != top || m.view.hit {
		t.Errorf("no match:\n%s", screen(m))
	}
	press(m, "n")
	if !strings.Contains(screen(m), "nothing matches zzz") {
		t.Errorf("n after no match:\n%s", screen(m))
	}
}

// n before any search says there is none; an empty search ends the
// marking; esc in the box closes it.
func TestViewerSearchNone(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "notes.txt", numbered(10, "beta", 3))
	press(m, "n")
	if !strings.Contains(screen(m), "no search yet") {
		t.Errorf("n:\n%s", screen(m))
	}
	press(m, "/")
	enterText(m, "beta")
	marks := func() string {
		var all string
		for _, row := range rowCells(t, m) {
			all += m.marked(row, true)
		}
		return all
	}
	if marks() != "beta" {
		t.Fatalf("not marked: %q", marks())
	}
	press(m, "/")
	enterText(m, "")
	if m.view.query != "" || marks() != "" {
		t.Error("still marked after an empty search")
	}
	press(m, "/", "esc")
	if m.pop != nil || m.view == nil {
		t.Error("esc did not close the box only")
	}
}

// A search typed in romaji finds Japanese text once the dictionary is
// loaded, as in a pane.
func TestViewerSearchMigemo(t *testing.T) {
	m, f := loaded(t, func(s *Settings) {
		s.Migemo = func() (*migemo.Dict, error) { return migemo.Load(strings.NewReader("ぎじゅつ\t技術\n")) }
	})
	run(m, m.loadMigemo())
	openText(t, m, f, "notes.txt", "one\ntwo\n新しい技術の話\nfour\n")
	press(m, "/")
	enterText(m, "gijutsu")
	if !m.view.hit || m.view.hitLine != 2 {
		t.Errorf("hit %v line %d", m.view.hit, m.view.hitLine+1)
	}
}

// What is found is marked, the match the viewer stands on apart, and the
// colors of the text stay around it.
func TestViewerSearchKeepsColors(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "main.go", "package main\n\nfunc main() {\n\treturn \"main\"\n}\n")
	body := func() string { return strings.Join(plainLines(m)[:m.height-1], "\n") }
	plain := body()
	press(m, "/")
	enterText(m, "main")
	if body() != plain {
		t.Errorf("the text changed:\n%s", screen(m))
	}
	pal := m.palette()
	var cur, other string
	var funcRow []cell
	for _, row := range rowCells(t, m) {
		cur += m.marked(row, true)
		other += m.marked(row, false)
		if strings.Contains(text(row), "func main()") {
			funcRow = row
		}
	}
	if cur != "main" || other != "mainmain" {
		t.Errorf("stood-on marks %q, other marks %q", cur, other)
	}
	// "func" keeps its keyword color on the line that has a match, and the
	// text after the match is not marked.
	at := utf8.RuneCountInString(text(funcRow)[:strings.Index(text(funcRow), "func")])
	for i := range 4 {
		if c := funcRow[at+i]; !strings.EqualFold(c.style.fg, pal.Mauve) {
			t.Errorf("func is %s", c.style)
		}
	}
	for _, c := range funcRow[at+len("func main"):][:3] {
		if f, _ := m.found(c); f || c.style.underline {
			t.Errorf("the mark runs on: %q %s", c.text, c.style)
		}
	}
}

// w folds long lines at the width, with the colors of the text on each
// row and every row as wide as the screen; w again cuts them, and the
// line at the top stays.
func TestViewerWrap(t *testing.T) {
	m, f := loaded(t)
	long := "// " + strings.Repeat("word ", 50) + "end"
	openText(t, m, f, "main.go", numbered(30, "x")+"package main\n"+long+"\nvar x = 1\n"+numbered(40, "x"))
	press(m, "G")
	press(m, "g")
	m.scrollViewer(31) // the line after "package main"
	if topLine(m) != 32 {
		t.Fatalf("top %d", topLine(m))
	}
	cut := slices.Clone(plainLines(m))
	if strings.Contains(strings.Join(cut, "\n"), "end") {
		t.Fatalf("the long line is not cut:\n%s", screen(m))
	}
	press(m, "w")
	if !m.wrap || topLine(m) != 32 {
		t.Fatalf("wrap %v, top %d", m.wrap, topLine(m))
	}
	rows := rawRows(m)
	for i, r := range rows {
		if w := ansi.StringWidth(r); w != m.width {
			t.Errorf("row %d is %d cells: %q", i, w, r)
		}
	}
	if !strings.Contains(screen(m), "end") {
		t.Fatalf("the end of the line is not shown:\n%s", screen(m))
	}
	// The comment's color is on the rows after the fold.
	var inComment [][]cell
	for _, r := range rowCells(t, m)[2:] {
		if strings.Contains(text(r), "word") {
			inComment = append(inComment, r)
		}
	}
	if len(inComment) < 2 {
		t.Fatalf("the line did not fold:\n%s", screen(m))
	}
	for i, r := range inComment {
		at := strings.Index(text(r), "word")
		if c := r[at]; !strings.EqualFold(c.style.fg, m.palette().Dim) || !c.style.italic {
			t.Errorf("row %d of the comment lost its color: %s", i, c.style)
		}
	}
	// Nothing is lost at the folds.
	var joined strings.Builder
	for _, r := range rowCells(t, m)[2 : m.height-2] {
		joined.WriteString(text(r[1 : m.width-2]))
	}
	if !strings.Contains(strings.ReplaceAll(joined.String(), " ", ""), strings.ReplaceAll(long, " ", "")) {
		t.Errorf("text lost in the fold:\n%s", screen(m))
	}
	press(m, "w")
	if m.wrap || topLine(m) != 32 || strings.Contains(screen(m), "end") {
		t.Errorf("wrap off: top %d\n%s", topLine(m), screen(m))
	}
}

// A wide character that does not fit at the end of a row goes to the next
// one; rows keep the width.
func TestViewerWrapWide(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "notes.txt", strings.Repeat("日本語", 60)+"\n")
	press(m, "w")
	for i, r := range rawRows(m) {
		if w := ansi.StringWidth(r); w != m.width {
			t.Errorf("row %d is %d cells", i, w)
		}
	}
	if got := strings.Count(screen(m), "日"); got != 60 {
		t.Errorf("%d of 60 日 shown", got)
	}
}

// With the lines cut, left and right scroll them sideways, to the end of
// the longest and back; wrapped, they say there is nothing to scroll.
func TestViewerSideways(t *testing.T) {
	m, f := loaded(t)
	long := strings.Repeat("0123456789", 20)
	openText(t, m, f, "notes.txt", "short\n"+long+"\n")
	if strings.Contains(screen(m), "0123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012") {
		t.Fatal("not cut")
	}
	press(m, "left")
	if m.view.left != 0 {
		t.Errorf("left of the start: %d", m.view.left)
	}
	press(m, "right")
	if m.view.left != sideStep || !strings.Contains(screen(m), "89012345") {
		t.Errorf("right: left %d\n%s", m.view.left, screen(m))
	}
	if strings.Contains(plainLines(m)[2], "short") {
		t.Errorf("the short line is still at its start:\n%s", screen(m))
	}
	for range 100 {
		press(m, "l")
	}
	if want := 200 - (m.width - 3); m.view.left != want || !strings.HasSuffix(strings.TrimRight(plainLines(m)[3], " │↑↓█"), "89") {
		t.Errorf("end: left %d, want %d:\n%s", m.view.left, want, screen(m))
	}
	press(m, "h")
	if m.view.left != 200-(m.width-3)-sideStep {
		t.Errorf("h: %d", m.view.left)
	}
	press(m, "w", "right")
	if m.view.left != 0 || !strings.Contains(screen(m), "the lines are wrapped") {
		t.Errorf("wrapped: left %d\n%s", m.view.left, screen(m))
	}
}

// # shows and hides the line numbers, which start as [viewer] line_numbers
// says and stay as they were left for the next file; a folded line has
// its number once.
func TestViewerLineNumbers(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "notes.txt", numbered(120, "x")+strings.Repeat("a", 250)+"\n")
	if strings.Contains(plainLines(m)[2], "1 line 1") {
		t.Fatalf("numbers shown at the start:\n%s", screen(m))
	}
	press(m, "#")
	if got := plainLines(m)[2]; !strings.Contains(got, "│  1 line 1") {
		t.Errorf("numbers: %q", got)
	}
	press(m, "#")
	if strings.Contains(plainLines(m)[2], "  1 line 1") {
		t.Error("numbers not hidden")
	}
	press(m, "#", "w", "G")
	rows := plainLines(m)
	last := rows[m.height-3]
	if !strings.Contains(last, "│    ") {
		t.Errorf("a folded row has a number:\n%s", screen(m))
	}
	if strings.Count(screen(m), "121 a") != 1 {
		t.Errorf("the number of a folded line is not once:\n%s", screen(m))
	}
	// The next file is shown as this one was left.
	press(m, "esc")
	openText(t, m, f, "other.txt", "one\ntwo\n")
	if !strings.Contains(plainLines(m)[2], "1 one") {
		t.Errorf("not kept:\n%s", screen(m))
	}

	m2, f2 := loaded(t, func(s *Settings) { s.LineNumbers = true })
	openText(t, m2, f2, "notes.txt", "one\ntwo\n")
	if !strings.Contains(plainLines(m2)[2], "1 one") {
		t.Errorf("the setting is not the start:\n%s", screen(m2))
	}
}

// : asks for a line and puts it at the top; one past the ends is the
// nearest; what is not a number is said in the box.
func TestViewerGotoLine(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "notes.txt", numbered(100, "x"))
	press(m, ":")
	if _, ok := m.pop.(*gotoPopup); !ok {
		t.Fatalf("no box: %T", m.pop)
	}
	enterText(m, "30")
	if m.pop != nil || topLine(m) != 30 || !strings.Contains(plainLines(m)[2], "line 30") {
		t.Errorf("top %d:\n%s", topLine(m), screen(m))
	}
	press(m, ":")
	enterText(m, "9999")
	if got := topLine(m); got != 100-m.viewerRoom()+1 || !strings.Contains(screen(m), "went to line 100") {
		t.Errorf("past the end: top %d\n%s", got, screen(m))
	}
	press(m, ":")
	enterText(m, "0")
	if topLine(m) != 1 || !strings.Contains(screen(m), "went to line 1") {
		t.Errorf("0: top %d", topLine(m))
	}
	press(m, ":")
	enterText(m, "ab")
	if m.pop == nil || !strings.Contains(screen(m), "not a line number") {
		t.Errorf("not a number:\n%s", screen(m))
	}
	press(m, "esc", "esc")
	if m.pop != nil || m.view == nil {
		t.Error("esc")
	}
}

// With the lines wrapped, a line is the first row of it.
func TestViewerGotoLineWrapped(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "notes.txt", strings.Repeat(strings.Repeat("x", 250)+"\n", 40))
	press(m, "w", ":")
	enterText(m, "5")
	if topLine(m) != 5 || m.view.top != 4*3 {
		t.Errorf("top line %d, row %d", topLine(m), m.view.top)
	}
}

// e opens the editor at the line at the top, with {line}; with no {line}
// in the editor, the file only.
func TestViewerEdit(t *testing.T) {
	m, f := loaded(t, func(s *Settings) { s.Editor = []string{"nvim", "+{line}", "{paths}"} })
	openText(t, m, f, "notes.txt", numbered(100, "x"))
	args, ok := m.editArgs()
	if !ok || !slices.Equal(args, []string{"nvim", "+1", viewedPath}) {
		t.Fatalf("at the top: %v", args)
	}
	press(m, ":")
	enterText(m, "42")
	if cmd := m.key(keyOf("e")); cmd == nil {
		t.Fatalf("e started nothing:\n%s", screen(m))
	}
	args, _ = m.editArgs()
	if !slices.Equal(args, []string{"nvim", "+42", viewedPath}) {
		t.Errorf("at line 42: %v", args)
	}
	// After the editor, the file is read again.
	f.files[viewedPath] = []byte("changed\n")
	_, cmd := m.Update(ranMsg{name: "edit", terminal: true})
	run(m, cmd)
	settle(m)
	if !strings.Contains(screen(m), "changed") {
		t.Errorf("not read again:\n%s", screen(m))
	}

	m, f = loaded(t, func(s *Settings) { s.Editor = []string{"vim", "-p", "{paths}"} })
	openText(t, m, f, "notes.txt", numbered(100, "x"))
	press(m, ":")
	enterText(m, "42")
	if args, _ = m.editArgs(); !slices.Equal(args, []string{"vim", "-p", viewedPath}) {
		t.Errorf("no {line}: %v", args)
	}

	m, f = loaded(t)
	openText(t, m, f, "notes.txt", "x\n")
	if cmd := m.key(keyOf("e")); cmd != nil || !strings.Contains(screen(m), "edit: no editor is set") {
		t.Errorf("no editor:\n%s", screen(m))
	}
}

// With the lines wrapped, the line at the top is the file's, not the row.
func TestViewerEditWrapped(t *testing.T) {
	m, f := loaded(t, func(s *Settings) { s.Editor = []string{"nvim", "+{line}", "{paths}"} })
	openText(t, m, f, "notes.txt", strings.Repeat(strings.Repeat("x", 250)+"\n", 40))
	press(m, "w", ":")
	enterText(m, "7")
	press(m, "j")
	if args, _ := m.editArgs(); !slices.Equal(args, []string{"nvim", "+7", viewedPath}) {
		t.Errorf("%v", args)
	}
}

// e is refused for a file inside a zip, as in a pane.
func TestViewerEditInZip(t *testing.T) {
	m, f := withZip(t)
	m.set.Editor = []string{"nvim", "+{line}", "{paths}"}
	inZip(t, m, f)
	f.files = map[string][]byte{"/home/me/src/tfx/a.zip:/top.txt": []byte("hello\n")}
	onto(t, m, "top.txt")
	press(m, "enter")
	settle(m)
	if m.view == nil {
		t.Fatalf("not viewed:\n%s", screen(m))
	}
	if cmd := m.key(keyOf("e")); cmd != nil || !strings.Contains(screen(m), "not on the disk") || !strings.Contains(screen(m), "editor:") {
		t.Errorf("not refused (%v):\n%s", cmd, screen(m))
	}
}

// A question of a job waits while the box of a search or a line is open,
// and a key typed in it does not answer it.
func TestViewerHoldsQuestions(t *testing.T) {
	for _, open := range []string{"/", ":"} {
		m, f := loaded(t)
		openText(t, m, f, "notes.txt", numbered(10, "x"))
		keys(m, open)
		q := &engine.Question{Src: "/a/x.txt", Dst: "/b/x.txt"}
		jobEvent(m, engine.Job{ID: 7, Spec: engine.JobSpec{Kind: engine.JobCopy, Sources: []string{"/a/x.txt"}, Dest: "/b"}, State: engine.JobAsking, Question: q})
		keys(m, "o")
		if len(f.answers) != 0 || m.view == nil {
			t.Fatalf("%s: the question took the key: answers %v", open, f.answers)
		}
		keys(m, "esc", "esc") // the first empties the box, which has the o
		if _, ok := m.pop.(*conflictPopup); !ok {
			t.Errorf("%s: the question was not asked after the box", open)
		}
	}
}

// The viewer's keys are in the ? list and the palette, and are those of
// [keys].
func TestViewerKeysListed(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "notes.txt", "one\n")
	press(m, "?")
	body := strings.Join(m.pop.spec(m).body, "\n")
	for _, want := range []string{"in the viewer", "go to line", "editor at this line", "next match"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q is not in the list", want)
		}
	}
	press(m, "esc", "ctrl+p")
	var words []string
	for _, c := range m.paletteCommands() {
		words = append(words, c.help)
	}
	if !slices.Contains(words, "wrap") || slices.Contains(words, "copy") {
		t.Errorf("palette over the viewer: %v", words)
	}
	press(m, "esc")
}

// Text drawn in the viewer, with wrapping and numbers, as a golden.
func TestViewerGolden(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "main.go", "package main\n\nimport \"fmt\"\n\n// "+strings.Repeat("a comment that is longer than the screen is wide, ", 3)+"\nfunc main() {\n\tfmt.Println(\"hello, main\")\n}\n")
	press(m, "w", "#", "/")
	enterText(m, "main")
	golden(t, "viewer-wrap", m)
}

// The match stood on is dropped when the file is read again, since the
// lines may not be those it was in: N goes on from the top of the screen.
func TestViewerSearchAfterReread(t *testing.T) {
	m, f := loaded(t, func(s *Settings) { s.Editor = []string{"true"} })
	openText(t, m, f, "notes.txt", "a\nfoo foo foo\nb\n")
	press(m, "/")
	enterText(m, "foo")
	press(m, "n", "n")
	f.files[viewedPath] = []byte("new\na\nb\nc\n")
	_, cmd := m.Update(ranMsg{name: "edit", terminal: true})
	run(m, cmd)
	settle(m)
	if m.view.hit {
		t.Error("still stands on a match of the old text")
	}
	press(m, "N")
	press(m, "n")
	if m.view.hit || !strings.Contains(screen(m), "nothing matches foo") {
		t.Errorf("hit %v:\n%s", m.view.hit, screen(m))
	}
}

// With line numbers, the note under a cut text has no number, whatever
// the digits of the last line.
func TestViewerNumbersWithNote(t *testing.T) {
	for _, n := range []int{9, 99} {
		m, f := loaded(t)
		m.numbers = true
		text := numbered(n, "x")
		path := "/home/me/src/tfx/notes.txt"
		f.files = map[string][]byte{path: []byte(text)}
		run(m, m.openViewer(path, int64(len(text))+1000, false))
		settle(m)
		m.scrollViewer(1 << 20)
		if !strings.Contains(screen(m), "(the first") {
			t.Fatalf("%d: no note:\n%s", n, screen(m))
		}
		m.render()
	}
}

// What a search marks in a long line is found once, not for each draw and
// each key.
func TestViewerSearchLongLine(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "data.json", "{"+strings.Repeat(`"name":"x",`, 20000)+"}\n")
	press(m, "/")
	enterText(m, "name")
	start := time.Now()
	for range 3 {
		m.render()
	}
	press(m, "w")
	m.render()
	press(m, "n", "n", "N")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}

// A match that ends a comment does not leave the text after it italic.
func TestViewerMarkEndsItalics(t *testing.T) {
	m, f := loaded(t)
	openText(t, m, f, "main.go", "/* x */ y\n")
	press(m, "/")
	enterText(m, "x */")
	for _, row := range rowCells(t, m) {
		if i := strings.Index(text(row), "x */ y"); i >= 0 {
			i = utf8.RuneCountInString(text(row)[:i])
			if c := row[i+5]; c.text != "y" || c.style.italic {
				t.Errorf("after the match: %q %s", c.text, c.style)
			}
			return
		}
	}
	t.Fatalf("not on the screen:\n%s", screen(m))
}
