package tui

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/babarot/tfx/internal/engine"
)

// onto puts the cursor of the active pane on name.
func onto(t *testing.T, m *Model, name string) {
	t.Helper()
	p := m.panes[m.active].tab()
	for i, r := range p.rows() {
		if r.Name == name {
			p.moveTo(i)
			return
		}
	}
	t.Fatalf("no %q", name)
}

// args is an action that writes its arguments to out, a line each.
func args(out string, run ...string) []string {
	return append([]string{"sh", "-c", `printf '%s\n' "$@" > "$0"`, out}, run...)
}

func withActions(dir string, as ...Action) startOpt {
	return func(s *Settings) { s.Dir, s.Actions = dir, as }
}

// An action's key runs it on the marked files, in the pane's directory,
// and both panes are read again after.
func TestActionRuns(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(t.TempDir(), "out")
	m, f := loaded(t, withActions(dir, Action{Key: "z", Name: "list", Run: args(out, "{dir}", "{paths}")}))
	onto(t, m, "README.md")
	press(m, "space")
	onto(t, m, "build.sh")
	press(m, "space")
	reloads := f.reloads
	press(m, "z")
	got, _ := os.ReadFile(out)
	want := dir + "\n" + filepath.Join(dir, "build.sh") + "\n" + filepath.Join(dir, "README.md") + "\n"
	if string(got) != want {
		t.Errorf("ran with\n%s\nwant\n%s", got, want)
	}
	if f.reloads != reloads+2 || len(m.panes[0].tab().marks) != 0 || m.commands != 0 {
		t.Errorf("reloads %d, marks %v, running %d", f.reloads-reloads, m.panes[0].tab().marks, m.commands)
	}
	if !strings.Contains(screen(m), "list: done") {
		t.Errorf("the status line does not say it ran:\n%s", screen(m))
	}
}

// An action asks first when it says so, showing what will run; one that
// takes a single file is refused for several, and a failure is told.
func TestActionAsksAndRefuses(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(t.TempDir(), "out")
	m, _ := loaded(t, withActions(dir,
		Action{Key: "z", Name: "zip", Run: args(out, "{paths}"), Confirm: true},
		Action{Key: "Z", Name: "one", Run: args(out, "{path}")},
		Action{Key: "X", Name: "fail", Run: []string{"sh", "-c", "echo broke >&2; exit 1"}},
		Action{Key: "W", Name: "say", Run: []string{"sh", "-c", "echo first; printf 'last\\033[2J'"}},
	))
	onto(t, m, "README.md")
	press(m, "z")
	if _, ok := m.pop.(*confirmPopup); !ok || !strings.Contains(screen(m), "Run zip on README.md?") {
		t.Fatalf("no question:\n%s", screen(m))
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("it ran before the answer")
	}
	press(m, "y")
	if got, _ := os.ReadFile(out); string(got) != filepath.Join(dir, "README.md")+"\n" {
		t.Errorf("after yes: %q", got)
	}
	onto(t, m, "README.md")
	press(m, "space", "space", "Z")
	if !strings.Contains(screen(m), "one: {path} is one file, and 2 are marked") {
		t.Errorf("not refused:\n%s", screen(m))
	}
	press(m, "W")
	if !strings.Contains(screen(m), "say: last^[[2J") {
		t.Errorf("the last line it wrote is not shown, made visible:\n%s", screen(m))
	}
	press(m, "X")
	if !strings.Contains(screen(m), "fail: sh: exit status 1: broke") {
		t.Errorf("the failure is not told:\n%s", screen(m))
	}
}

// The palette offers the actions by name, and help lists them.
func TestActionInPaletteAndHelp(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(t.TempDir(), "out")
	m, _ := loaded(t, withActions(dir, Action{Name: "make thumbnails", Run: args(out, "{dir}")}))
	press(m, "ctrl+p", "t", "h", "u", "m", "b")
	if !strings.Contains(screen(m), "make thumbnails") {
		t.Fatalf("not in the palette:\n%s", screen(m))
	}
	press(m, "enter")
	if got, _ := os.ReadFile(out); string(got) != dir+"\n" {
		t.Errorf("from the palette: %q", got)
	}
	press(m, "?")
	if body := strings.Join(m.pop.spec(m).body, "\n"); !strings.Contains(body, "yours, in a pane\n  (none)         make thumbnails") {
		t.Errorf("not in help:\n%s", body)
	}
}

// edit gives the editor the terminal with the file, and refuses a
// directory; a terminal action is not counted as running.
func TestEdit(t *testing.T) {
	m, _ := loaded(t, func(s *Settings) { s.Editor = []string{"vim", "-p", "{paths}"} })
	onto(t, m, "docs")
	press(m, "e")
	if !strings.Contains(screen(m), "edit: docs is a directory") {
		t.Errorf("not refused:\n%s", screen(m))
	}
	onto(t, m, "README.md")
	cmd := m.key(keyOf("e"))
	if cmd == nil || m.commands != 0 {
		t.Fatalf("cmd %v, running %d", cmd, m.commands)
	}
	m.Update(ranMsg{name: "edit", terminal: true})
	if m.commands != 0 {
		t.Errorf("running %d after the editor", m.commands)
	}
}

// Quitting while a command runs asks first.
func TestQuitWithCommand(t *testing.T) {
	m, _ := loaded(t, withActions(t.TempDir(), Action{Key: "z", Name: "slow", Run: []string{"sleep", "60"}}))
	cmd := m.key(keyOf("z")) // started, not waited for
	if cmd == nil || m.commands != 1 {
		t.Fatalf("running %d", m.commands)
	}
	if quits(m.key(keyOf("q"))) {
		t.Fatal("quit without asking")
	}
	if !strings.Contains(screen(m), "a command is running.") || strings.Contains(screen(m), "writing is removed") {
		t.Errorf("the question:\n%s", screen(m))
	}
	bye := m.key(keyOf("y"))
	if !quits(bye) {
		t.Error("yes did not quit")
	}
	if msg, ok := cmd().(ranMsg); !ok || msg.err == nil {
		t.Error("the command was not stopped")
	}
}

// The image is taken off the terminal while the editor has it, and sent
// again after.
func TestEditHidesImages(t *testing.T) {
	m, f := loaded(t, func(s *Settings) { s.Editor = []string{"true"} })
	var sent []string
	m.gfx = func(seq string) tea.Cmd { sent = append(sent, seq); return nil }
	m.Update(uv.CellSizeEvent{Width: 10, Height: 20})
	m.Update(uv.KittyGraphicsEvent{Options: kittyOptions(kittyQueryID), Payload: []byte("OK")})
	f.files = map[string][]byte{"/home/me/src/tfx/photo.heic": pngData(t, 200, 100)}
	press(m, "v")
	onto(t, m, "photo.heic")
	settle(m)
	if len(sent) != 1 {
		t.Fatalf("sent %q", short(sent))
	}
	_, cmd := m.Update(keyOf("e")) // the editor is not run
	msgs(cmd)
	settle(m)
	if len(sent) != 2 || !strings.Contains(sent[1], "a=d") {
		t.Fatalf("while the editor has the terminal: %q", short(sent))
	}
	m.Update(ranMsg{name: "edit", terminal: true})
	settle(m)
	if len(sent) != 3 || sent[2] != sent[0] {
		t.Errorf("after the editor: %q", short(sent))
	}
}

// O asks before opening many files at once; an action that takes no file
// leaves the marks.
func TestOpenManyAndMarks(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	m, _ := loaded(t, withActions(t.TempDir(), Action{Key: "z", Name: "make", Run: args(out, "{print}")}), func(s *Settings) { s.Open = []string{"true", "{paths}"} })
	onto(t, m, "docs")
	press(m, "space", "space", "space", "space", "space", "space")
	press(m, "z")
	if got, _ := os.ReadFile(out); string(got) != "{print}\n" || len(m.panes[0].tab().marks) != 6 {
		t.Errorf("ran with %q, marks %d", got, len(m.panes[0].tab().marks))
	}
	press(m, "O")
	if _, ok := m.pop.(*confirmPopup); !ok || m.commands != 0 {
		t.Fatalf("opened 6 without asking: %d", m.commands)
	}
	press(m, "y")
	if len(m.panes[0].tab().marks) != 0 {
		t.Error("the marks stay after opening")
	}
}

// With no editor set, edit runs nothing: the file would be the program.
func TestEditWithNoEditor(t *testing.T) {
	m, _ := loaded(t)
	onto(t, m, "build.sh")
	if cmd := m.key(keyOf("e")); cmd != nil || !strings.Contains(screen(m), "no editor is set") {
		t.Errorf("cmd %v:\n%s", cmd, screen(m))
	}
}

// bulk is a screen with a bulk rename command set, whose log goes to the
// buffer returned.
func bulk(t *testing.T, opts ...startOpt) (*Model, *fakeEngine, *bytes.Buffer) {
	t.Helper()
	set := func(s *Settings) { s.BulkRename = []string{"naminator", "-v", "{paths}"} }
	m, f := loaded(t, append([]startOpt{set}, opts...)...)
	var log bytes.Buffer
	m.log = slog.New(slog.NewTextHandler(&log, nil))
	return m, f, &log
}

// r with files marked gives the bulk rename command the terminal with
// their full paths, in their directory, and both panes are read again
// when it ends.
func TestBulkRename(t *testing.T) {
	m, f, log := bulk(t)
	onto(t, m, "README.md")
	press(m, "space")
	onto(t, m, "build.sh")
	press(m, "space")
	cmd := m.key(keyOf("r"))
	if cmd == nil || !m.lent || m.commands != 0 || m.pop != nil {
		t.Fatalf("cmd %v, terminal lent %v, running %d, popup %T", cmd, m.lent, m.commands, m.pop)
	}
	if got := log.String(); !strings.Contains(got, "dir="+home) || !strings.Contains(got, "naminator -v "+home+"/build.sh "+home+"/README.md") {
		t.Errorf("ran as\n%s", got)
	}
	if len(m.panes[0].tab().marks) != 0 {
		t.Errorf("marks %v", m.panes[0].tab().marks)
	}
	reloads := f.reloads
	m.Update(ranMsg{name: "rename", terminal: true})
	if m.lent || f.reloads != reloads+2 {
		t.Errorf("lent %v, reloads %d", m.lent, f.reloads-reloads)
	}
}

// Input that arrives after r has lent the terminal and before the command
// has ended starts nothing; keys work again once it has ended.
func TestInputWaitsWhileTheTerminalIsLent(t *testing.T) {
	m, f, _ := bulk(t)
	m.panes[1].tab().path = "/other"
	onto(t, m, "README.md")
	press(m, "space")
	m.Update(keyOf("r"))
	if !m.lent {
		t.Fatal("the terminal is not lent")
	}
	for _, k := range []string{"c", "m", "d", "D", "r", "?"} {
		m.Update(keyOf(k))
	}
	if len(f.started) != 0 || m.pop != nil || len(m.jobs) != 0 {
		t.Fatalf("started %v, popup %T", f.started, m.pop)
	}
	m.Update(ranMsg{name: "rename", terminal: true})
	press(m, "c")
	if len(f.started) != 1 {
		t.Errorf("after the command, c started %v", f.started)
	}
}

// Without a command r refuses marked files and says how to set one; with
// none marked it renames the one file, as before.
func TestBulkRenameNotSet(t *testing.T) {
	m, _ := loaded(t)
	onto(t, m, "README.md")
	press(m, "space", "k", "r")
	if m.pop != nil || !strings.Contains(screen(m), "set [rename] bulk_command") {
		t.Errorf("not refused with the hint:\n%s", screen(m))
	}
	m, _, _ = bulk(t)
	onto(t, m, "README.md")
	press(m, "r")
	if _, ok := m.pop.(*renamePopup); !ok || m.lent {
		t.Errorf("without marks: popup %T, lent %v", m.pop, m.lent)
	}
}

// It is refused while a job runs, and runs once the job has ended.
func TestBulkRenameWaitsForJobs(t *testing.T) {
	m, _, log := bulk(t)
	m.jobs = map[uint64]engine.Job{1: {ID: 1, State: engine.JobRunning}}
	onto(t, m, "README.md")
	press(m, "space", "k")
	if cmd := m.key(keyOf("r")); cmd != nil || m.lent || !strings.Contains(screen(m), "wait for the jobs to end") {
		t.Errorf("not refused:\n%s", screen(m))
	}
	if len(m.panes[0].tab().marks) != 1 || log.Len() != 0 {
		t.Errorf("marks %v, log %q", m.panes[0].tab().marks, log)
	}
	m.jobs[1] = engine.Job{ID: 1, State: engine.JobDone}
	if cmd := m.key(keyOf("r")); cmd == nil || !m.lent {
		t.Error("not run after the job ended")
	}
}

// Inside a zip it is refused, marked files or not.
func TestBulkRenameInZip(t *testing.T) {
	m, f := withZip(t)
	m.set.BulkRename = []string{"naminator", "{paths}"}
	inZip(t, m, f)
	onto(t, m, "top.txt")
	press(m, "space", "k", "r")
	if m.lent || !strings.Contains(screen(m), "an archive is read only") {
		t.Errorf("not refused:\n%s", screen(m))
	}
}

// In a tree, files marked in one directory run there, and files marked in
// several run in the tab's directory.
func TestBulkRenameInATree(t *testing.T) {
	m, f, log := bulk(t, func(s *Settings) { s.Tree = true })
	unfoldDocs(t, m, f)
	onto(t, m, "a.txt")
	press(m, "space")
	onto(t, m, "README.md")
	press(m, "space")
	m.key(keyOf("r"))
	if got := log.String(); !strings.Contains(got, "dir="+home+"/docs ") || !strings.Contains(got, home+"/docs/a.txt "+home+"/docs/README.md") {
		t.Errorf("one directory:\n%s", got)
	}
	m.Update(ranMsg{name: "rename", terminal: true})
	log.Reset()
	onto(t, m, "a.txt")
	press(m, "space")
	onto(t, m, "src")
	press(m, "space")
	m.key(keyOf("r"))
	if got := log.String(); !strings.Contains(got, "dir="+home+" ") || !strings.Contains(got, home+"/docs/a.txt "+home+"/src") {
		t.Errorf("several directories:\n%s", got)
	}
}
