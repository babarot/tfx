package tui

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/logging"
)

// logged is a screen whose log has a few records, the last a failure of a
// program with what it wrote to stderr.
func logged(t *testing.T) *Model {
	t.Helper()
	recs := logging.NewRecords(50, func() time.Time { return clock })
	log := slog.New(recs.Handler(slog.LevelDebug)).With(logging.KeyRun, "r1")
	log.Info("start", logging.KeyVersion, "dev", logging.KeyDir, "/home/me/src/tfx")
	for i := range 6 {
		log.Info("copy", logging.KeyJob, i, logging.KeyPaths, "/home/me/a\n/home/me/b", logging.KeyTo, "/home/me/backup")
	}
	log.Error("run failed", "name", "sync", logging.KeyErr, "rsync: exit status 23",
		logging.KeyStderr, "link_stat \"/x\" failed\n\tat frame 1\nrsync error: some files were not transferred")
	log.Info("rename", logging.KeyPaths, "/home/me/c", logging.KeyTo, "/home/me/d")
	m, _ := loaded(t, func(s *Settings) { s.Records = recs })
	return m
}

// rowOf is the row of the screen the first line holding text is on.
func rowOf(t *testing.T, m *Model, text string) int {
	t.Helper()
	for i, l := range plainLines(m) {
		if strings.Contains(l, text) {
			return i
		}
	}
	t.Fatalf("%q is not on the screen:\n%s", text, screen(m))
	return 0
}

// The log area shows a value of several lines by its count; opened by a
// click, it shows each attribute on a line of its own and each line of a
// value, at the record clicked, and a click outside closes it.
func TestLogOpens(t *testing.T) {
	m := logged(t)
	text := strings.Join(plainLines(m), "\n")
	if !strings.Contains(text, "stderr=[3 lines]") {
		t.Fatalf("stderr not counted:\n%s", text)
	}
	// The first record the area shows has enough lines under it to be
	// the top of the open log.
	click(m, 10, rowOf(t, m, "copy  job=4"))
	if !m.logOpen {
		t.Fatal("not opened")
	}
	lines := plainLines(m)
	top := rowOf(t, m, "click outside to close")
	if !strings.Contains(lines[top+1], "INFO  copy") || !strings.Contains(lines[top+2], "job    4") {
		t.Errorf("not at the record clicked:\n%s", screen(m))
	}
	press(m, "G")
	lines = plainLines(m)
	want := []string{
		"name    sync",
		"err     rsync: exit status 23",
		"stderr  link_stat \"/x\" failed",
		"            at frame 1",
		"rsync error: some files were not transferred",
	}
	body := strings.Join(lines[top+1:top+m.logOpenRows()-1], "\n")
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("%q not shown:\n%s", w, body)
		}
	}
	if strings.Contains(body, "r1") {
		t.Errorf("the run's ID is shown:\n%s", body)
	}
	if top != m.height-1-m.logOpenRows() {
		t.Errorf("drawn from row %d", top)
	}

	click(m, 10, 1)
	if m.logOpen {
		t.Error("a click outside did not close it")
	}
	if cursorName(m, 0) != cursorName(m, 1) {
		t.Error("the click reached the pane behind")
	}
}

// The open log takes the keys: the nav keys scroll it and leave the panes
// alone, esc closes it, and a popup that opens closes it.
func TestLogKeys(t *testing.T) {
	m := logged(t)
	m.openLog(0)
	if l := plainLines(m)[rowOf(t, m, "click outside to close")+1]; !strings.Contains(l, "INFO  start") {
		t.Errorf("record 0 is not at the top: %q", l)
	}
	before := cursorName(m, 0)
	press(m, "j", "j")
	if m.logTop != 2 || cursorName(m, 0) != before {
		t.Errorf("top %d, cursor %q", m.logTop, cursorName(m, 0))
	}
	press(m, "G")
	if !m.logFollow {
		t.Error("not following at the end")
	}
	press(m, "esc")
	if m.logOpen {
		t.Error("esc did not close it")
	}
	m.openLog(-1)
	m.openPopup(&helpPopup{})
	if m.logOpen {
		t.Error("open with a popup")
	}
}

// A click on the status line saying a failure opens the log at the record
// of that failure, though others came after it; a failure with no record
// of its own opens it at the end.
func TestStatusOpensLog(t *testing.T) {
	m := logged(t)
	click(m, 3, m.height-1)
	if m.logOpen {
		t.Fatal("opened with no failure said")
	}
	log := slog.New(m.set.Records.Handler(slog.LevelDebug))
	log.Error("quick look failed", logging.KeyErr, "osascript: exit status 1")
	m.fail("Quick Look: osascript: exit status 1")
	for i := range 10 {
		log.Info("read", logging.KeyDir, "/home/me/src", "n", i)
	}
	click(m, 3, m.height-1)
	if !m.logOpen {
		t.Fatal("not opened")
	}
	top := rowOf(t, m, "click outside to close")
	if l := plainLines(m)[top+1]; !strings.Contains(l, "ERROR quick look failed") {
		t.Errorf("not at the failure said: %q\n%s", l, screen(m))
	}

	press(m, "esc")
	m.fail("src: permission denied") // a directory not read, not logged
	click(m, 3, m.height-1)
	if !m.logOpen || !m.logFollow {
		t.Errorf("open %v, following %v", m.logOpen, m.logFollow)
	}
}

// A job's question waits while the log is read, so that a key meant for
// the log does not answer it.
func TestQuestionWaitsForLog(t *testing.T) {
	m := logged(t)
	m.openLog(-1)
	q := &engine.Question{Src: "/a/x.txt", Dst: "/b/x.txt"}
	jobEvent(m, engine.Job{ID: 7, Spec: engine.JobSpec{Kind: engine.JobCopy, Sources: []string{"/a/x.txt"}, Dest: "/b"}, State: engine.JobAsking, Question: q})
	if m.pop != nil || !m.logOpen {
		t.Fatal("the question opened over the log")
	}
	press(m, "esc")
	m.Update(tickMsg{})
	if _, ok := m.pop.(*conflictPopup); !ok {
		t.Errorf("the question is not asked once the log is closed: %T", m.pop)
	}
}

// A long value folds at a space, under where the values start; a word
// longer than the room left is cut.
func TestWrapRuns(t *testing.T) {
	m := logged(t)
	runs := []styledText{{m.st.base, "    "}, {m.st.label, "k  "}, {m.st.logMsg, "aaa bbb ccc dddddddddddd"}}
	var got []string
	for _, l := range wrapRuns(runs, 14, 7, m.st.base) {
		got = append(got, strings.TrimRight(ansi.Strip(l.s), " "))
	}
	want := []string{"    k  aaa bbb", "       ccc ddd", "       ddddddd", "       dd"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q", got)
	}
}
