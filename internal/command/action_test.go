package command

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestExpand(t *testing.T) {
	one := Vars{Paths: []string{"/a/my file.txt"}, Dir: "/a", Other: "/b c"}
	two := Vars{Paths: []string{"/a/x", "/a/{dir}"}, Dir: "/a", Other: "/b"}
	for _, tt := range []struct {
		argv []string
		v    Vars
		want []string
		err  string
	}{
		{[]string{"vim", "--", "{path}"}, one, []string{"vim", "--", "/a/my file.txt"}, ""},
		{[]string{"cp", "{path}", "{other}/{name}.bak"}, one, []string{"cp", "/a/my file.txt", "/b c/my file.txt.bak"}, ""},
		{[]string{"tar", "-C", "{dir}", "-cf", "{other}/a.tar", "{paths}"}, two, []string{"tar", "-C", "/a", "-cf", "/b/a.tar", "/a/x", "/a/{dir}"}, ""},
		// A path is not read again: a file named {dir} stays so.
		{[]string{"echo", "{path}"}, Vars{Paths: []string{"/a/{dir}"}, Dir: "/a"}, []string{"echo", "/a/{dir}"}, ""},
		{[]string{"echo", "{paths}"}, Vars{}, []string{"echo"}, ""},
		{[]string{"echo", "{unknown}"}, one, []string{"echo", "{unknown}"}, ""},
		// {line} may be part of an argument, and is 1 when no line is given.
		{[]string{"nvim", "+{line}", "{paths}"}, Vars{Paths: []string{"/a/x"}, Line: 42}, []string{"nvim", "+42", "/a/x"}, ""},
		{[]string{"nvim", "+{line}", "{paths}"}, two, []string{"nvim", "+1", "/a/x", "/a/{dir}"}, ""},
		{[]string{"vim", "{path}"}, two, nil, "{path} is one file, and 2 are marked"},
		{[]string{"echo", "{name}"}, Vars{}, nil, "{name} is one file, and 0 are marked"},
		{[]string{"echo", "{paths}"}, Vars{Paths: slices.Repeat([]string{strings.Repeat("x", 1023)}, 200)}, nil, "run in parts"},
		{nil, one, nil, "no command"},
	} {
		got, err := Expand(tt.argv, tt.v)
		if tt.err != "" {
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("%q: %v, want %q", tt.argv, err, tt.err)
			}
			continue
		}
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%q: %q, %v, want %q", tt.argv, got, err, tt.want)
		}
	}
}

// An action runs in the pane's directory with its arguments as they are:
// no shell splits a name with a space or reads a $.
func TestRunAction(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	args, err := Expand([]string{"sh", "-c", `pwd -P > "$0"; printf '%s\n' "$@" >> "$0"`, out, "{paths}"},
		Vars{Paths: []string{"a b.txt", "$HOME", "it's"}, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := RunIn(context.Background(), dir, args); err != nil || out != "" {
		t.Fatal(out, err)
	}
	got, _ := os.ReadFile(out)
	real, _ := filepath.EvalSymlinks(dir)
	if want := real + "\na b.txt\n$HOME\nit's\n"; string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if out, err := RunIn(context.Background(), dir, []string{"sh", "-c", "yes | head -c 100000; echo; echo '  3 words  '"}); err != nil || out != "3 words" {
		t.Errorf("the last line: %q, %v", out, err)
	}
	_, err = RunIn(context.Background(), dir, []string{"sh", "-c", "echo bad >&2; exit 3"})
	if err == nil || !strings.Contains(err.Error(), "bad") {
		t.Errorf("a failure: %v", err)
	}
}

// A terminal program gets what Bubble Tea gives it.
func TestTerminal(t *testing.T) {
	dir := t.TempDir()
	c := NewTerminal(dir, []string{"sh", "-c", `read x; echo "$x in $(pwd -P)"; echo e >&2`})
	var stdout, stderr bytes.Buffer
	c.SetStdin(strings.NewReader("hi\n"))
	c.SetStdout(&stdout)
	c.SetStderr(&stderr)
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(dir)
	if stdout.String() != "hi in "+real+"\n" || stderr.String() != "e\n" {
		t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
	if err := NewTerminal(dir, []string{"sh", "-c", "exit 2"}).Run(); err == nil || !strings.HasPrefix(err.Error(), "sh:") {
		t.Errorf("a failure: %v", err)
	}
}

// Stopping a command stops what it started in the background too, and a
// command whose output a program it left holds open still ends.
func TestStopGroup(t *testing.T) {
	dir := t.TempDir()
	mark := filepath.Join(dir, "mark")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		_, err := RunIn(ctx, dir, []string{"sh", "-c", `(sleep 1; touch "$0") & wait`, mark})
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	if err := <-done; err == nil {
		t.Error("a stopped command did not fail")
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(mark); err == nil {
		t.Error("what the command started went on after it was stopped")
	}
	start := time.Now()
	if out, err := RunIn(context.Background(), dir, []string{"sh", "-c", "sleep 30 & echo started"}); err != nil || out != "started" {
		t.Errorf("left its output open: %q, %v", out, err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("waited %v for the output a background program held", d)
	}
}

// Quick Look refuses paths that would not fit one command line, as an
// action does, before it starts anything.
func TestQuickLookTooLong(t *testing.T) {
	err := QuickLook(context.Background(), []string{"/" + strings.Repeat("a", argLimit)})
	if err == nil || !strings.Contains(err.Error(), "KiB") {
		t.Errorf("err %v", err)
	}
}
