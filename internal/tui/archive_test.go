package tui

import (
	"strings"
	"testing"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// inZip shows the inside of a zip in the active pane: enter opens it, on
// a read-only volume.
func inZip(t *testing.T, m *Model, f *fakeEngine) {
	t.Helper()
	onto(t, m, "a.zip")
	press(m, "enter")
	if got := f.last(leftView); got != "/home/me/src/tfx/a.zip:" {
		t.Fatalf("opened %q", got)
	}
	m.Update(eventMsg{View: leftView, Gen: f.gens[leftView], Listing: model.Listing{Path: f.last(leftView),
		Volume: model.Volume{FSType: "zip", ReadOnly: true}, Entries: []model.Entry{dir("中身"), file("top.txt", 6)}}})
}

func withZip(t *testing.T) (*Model, *fakeEngine) {
	m, f := start(t, keymap.Default(), 100, 24)
	result(m, f, leftView, append(fixture(), file("a.zip", 652))...)
	result(m, f, rightView, fixture()...)
	return m, f
}

// enter opens a zip as a directory marked read only; what writes to it,
// or hands its files to another program, is refused, and backspace goes
// back to the directory it is in.
func TestZipOpens(t *testing.T) {
	m, f := withZip(t)
	inZip(t, m, f)
	if s := screen(m); !strings.Contains(s, "zip · read only") || !strings.Contains(s, "top.txt") {
		t.Errorf("not shown as a read-only directory:\n%s", s)
	}
	for _, k := range []string{"r", "K", "d", "D", "m", "e", "O", "Y", "U"} {
		press(m, k)
		if !strings.Contains(screen(m), "an archive is read only") && !strings.Contains(screen(m), "copies out of") && !strings.Contains(screen(m), "not on the disk") {
			t.Errorf("%s was not refused:\n%s", k, screen(m))
		}
	}
	if len(f.started) != 0 || f.renames != nil || m.pop != nil {
		t.Errorf("started %v, renames %v, popup %T", f.started, f.renames, m.pop)
	}
	// c copies out of it.
	onto(t, m, "top.txt")
	press(m, "c")
	if len(f.started) != 1 || f.started[0].Sources[0] != "/home/me/src/tfx/a.zip:/top.txt" || f.started[0].Dest != "/home/me/src/tfx" {
		t.Errorf("copy out: %+v", f.started)
	}
	press(m, "backspace")
	if got := f.last(leftView); got != "/home/me/src/tfx" {
		t.Errorf("back to %q", got)
	}
	result(m, f, leftView, append(fixture(), file("a.zip", 652))...)
	if got := cursorName(m, 0); got != "a.zip" {
		t.Errorf("the cursor is on %q, not the zip", got)
	}
}

// Nothing is copied or moved into a zip.
func TestZipIsNoDestination(t *testing.T) {
	m, f := withZip(t)
	inZip(t, m, f)
	press(m, "tab")
	onto(t, m, "README.md")
	press(m, "c")
	press(m, "m")
	if len(f.started) != 0 || !strings.Contains(screen(m), "move: an archive is read only") {
		t.Errorf("started %+v:\n%s", f.started, screen(m))
	}
}

// U extracts the zip under the cursor to a directory beside it named as
// it without .zip; on another file it says why not.
func TestExtract(t *testing.T) {
	m, f := withZip(t)
	onto(t, m, "README.md")
	press(m, "U")
	if len(f.started) != 0 || !strings.Contains(screen(m), "extract: README.md is not a zip") {
		t.Errorf("started %+v:\n%s", f.started, screen(m))
	}
	onto(t, m, "a.zip")
	press(m, "U")
	want := engine.JobSpec{Kind: engine.JobExtract, Sources: []string{"/home/me/src/tfx/a.zip:"}, Dest: "/home/me/src/tfx", As: "a"}
	if len(f.started) != 1 || f.started[0].Kind != want.Kind || f.started[0].Sources[0] != want.Sources[0] || f.started[0].Dest != want.Dest || f.started[0].As != want.As {
		t.Errorf("started %+v", f.started)
	}
	if !strings.Contains(screen(m), "extracting a.zip to a") {
		t.Errorf("not said:\n%s", screen(m))
	}
	// A name with nothing before .zip but dots is no name of its own;
	// such a name is hidden until the hidden files are shown.
	press(m, ".")
	for _, n := range []string{".zip", "..zip", "...zip"} {
		f.started = nil
		result(m, f, leftView, file(n, 1))
		onto(t, m, n)
		press(m, "U")
		if len(f.started) != 1 || f.started[0].As != n+"-extracted" {
			t.Errorf("%s extracts as %+v, cursor %q:\n%s", n, f.started, cursorName(m, 0), screen(m))
		}
	}
}

// The preview of a zip lists what is at its top.
func TestZipPreview(t *testing.T) {
	m, f := withZip(t)
	f.lists = map[string][]model.Entry{"/home/me/src/tfx/a.zip:": {dir("中身"), file("トップ.txt", 6)}}
	press(m, "v")
	onto(t, m, "a.zip")
	settle(m)
	s := screen(m)
	for _, want := range []string{"zip · 2 at its top", "中身/", "トップ.txt", "enter opens it as a read-only directory"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q:\n%s", want, s)
		}
	}
}
