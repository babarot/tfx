package command

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/babarot/tfx/internal/model"
)

func TestBatches(t *testing.T) {
	got, err := Batches([]string{"trash", "-v", "{paths}", "--"}, []string{"aaaa", "bbbb", "cccc"}, 22)
	if err != nil {
		t.Fatal(err)
	}
	// fixed: "trash " "-v " "-- " = 12; each path takes 5.
	want := [][]string{{"trash", "-v", "aaaa", "bbbb", "--"}, {"trash", "-v", "cccc", "--"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("Batches = %q", got)
	}
	if _, err := Batches([]string{"trash"}, []string{"a"}, 100); err == nil {
		t.Error("a command without {paths} was taken")
	}
	if _, err := Batches([]string{"trash", "{paths}"}, []string{strings.Repeat("x", 100)}, 50); err == nil {
		t.Error("a path too long was taken")
	}
}

// Each path is one argument, as it is on disk, with no shell between.
func TestRunPaths(t *testing.T) {
	dir := t.TempDir()
	odd := filepath.Join(dir, "a b; $(echo x) 'q'")
	if err := os.WriteFile(odd, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RunPaths(context.Background(), []string{"rm", "--", "{paths}"}, []string{odd}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(odd); !errors.Is(err, os.ErrNotExist) {
		t.Error("not removed")
	}
	err := RunPaths(context.Background(), []string{"rm", "--", "{paths}"}, []string{filepath.Join(dir, "none")})
	var pe *model.PathsError
	if !errors.As(err, &pe) || len(pe.Paths) != 1 || !strings.Contains(err.Error(), "rm") {
		t.Errorf("a failed run: %v", err)
	}
}

// Stream gives the items of the output as they come, split at the
// separator, an item cut by a read whole, and the last without one too.
func TestStream(t *testing.T) {
	var got [][]string
	err := Stream(context.Background(), []string{"sh", "-c", `printf 'a\0b c\0'; sleep 0.2; printf 'd'; printf 'e\0f'`}, 0, func(items []string) {
		got = append(got, items)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 2 {
		t.Errorf("not streamed: %q", got)
	}
	if all := slices.Concat(got...); !slices.Equal(all, []string{"a", "b c", "de", "f"}) {
		t.Errorf("items %q", all)
	}
	err = Stream(context.Background(), []string{"sh", "-c", "echo bad >&2; exit 2"}, 0, func([]string) {})
	if err == nil || !strings.Contains(err.Error(), "bad") {
		t.Errorf("a failure: %v", err)
	}
	if err := Stream(context.Background(), nil, 0, func([]string) {}); err == nil {
		t.Error("no command ran")
	}
}

// Stopping a stream stops the program and what it started, and Stream
// returns at once.
func TestStreamStops(t *testing.T) {
	dir := t.TempDir()
	mark := filepath.Join(dir, "mark")
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan struct{}, 1)
	done := make(chan error)
	go func() {
		done <- Stream(ctx, []string{"sh", "-c", `(sleep 1; touch "$0") & printf 'x\0'; wait`, mark}, 0, func([]string) {
			select {
			case first <- struct{}{}:
			default:
			}
		})
	}()
	<-first
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a stopped stream did not fail")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stream did not return once stopped")
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(mark); err == nil {
		t.Error("what the program started went on after it was stopped")
	}
}

func TestFound(t *testing.T) {
	if !Found("sh") || Found("tfx-no-such-program") {
		t.Error("Found is wrong")
	}
}
