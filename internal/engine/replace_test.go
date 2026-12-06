package engine_test

import (
	iofs "io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/model"
)

// contents are the contents of the files in dir, sorted.
func contents(t *testing.T, dir string) []string {
	t.Helper()
	var cs []string
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		cs = append(cs, read(t, filepath.Join(dir, e.Name())))
	}
	slices.Sort(cs)
	return cs
}

// overwrite copies src/a over dst/a, the user saying to replace it.
func overwrite(t *testing.T, d *disk, kind engine.JobKind) (j engine.Job, src, dst string) {
	t.Helper()
	src, dst = dirs(t)
	write(t, filepath.Join(src, "a"), "new")
	write(t, filepath.Join(dst, "a"), "old")
	j = run(t, d, engine.JobSpec{Kind: kind, Sources: []string{filepath.Join(src, "a")}, Dest: dst}, func(engine.Question) engine.Answer { return engine.Overwrite })
	return j, src, dst
}

// toOld fails a commit to a name a file being replaced is kept under.
func toOld(err error) func(from, to string) error {
	return func(_, to string) error {
		if strings.HasPrefix(filepath.Base(to), engine.OldPrefix) {
			return &os.LinkError{Op: "rename", New: to, Err: err}
		}
		return nil
	}
}

// toName fails a commit of the copy written to the name a.
func toName(err error) func(from, to string) error {
	return func(from, to string) error {
		if filepath.Base(to) == "a" && strings.HasPrefix(filepath.Base(from), engine.TempPrefix) {
			return &os.LinkError{Op: "rename", New: to, Err: err}
		}
		return nil
	}
}

// A move over a file, on a volume with no exchange, puts the source at
// the name and leaves nothing of the file replaced, nor the source.
func TestMoveOverwriteWithoutExchange(t *testing.T) {
	j, src, dst := overwrite(t, &disk{noExchange: true}, engine.JobMove)
	if j.State != engine.JobDone || len(j.Failed) > 0 || len(j.Notes) > 0 {
		t.Fatalf("state %v, failed %s, notes %v", j.State, failed(j), j.Notes)
	}
	if got := contents(t, dst); !slices.Equal(got, []string{"new"}) {
		t.Errorf("the destination holds %q", got)
	}
	if exists(filepath.Join(src, "a")) {
		t.Error("the source is still there")
	}
}

// An exchange that fails, swapping nothing, leaves the file the user chose
// as it was, and nothing of the copy.
func TestFailedExchangeLeavesTheFile(t *testing.T) {
	j, _, dst := overwrite(t, &disk{exchangeErr: &os.LinkError{Op: "exchange", Err: iofs.ErrPermission}}, engine.JobCopy)
	if len(j.Failed) != 1 {
		t.Fatalf("failed %s", failed(j))
	}
	if got := contents(t, dst); !slices.Equal(got, []string{"old"}) {
		t.Errorf("the destination holds %q", got)
	}
}

// When the file swapped out is not the one the user chose, it is kept:
// under the name of the copy written when it cannot be moved to a name of
// its own, and told of.
func TestAnotherFileSwappedOutIsKept(t *testing.T) {
	d := &disk{commitErr: toOld(iofs.ErrPermission)}
	d.beforeExchange = func(_, b string) {
		write(t, b+".x", "theirs")
		if err := os.Rename(b+".x", b); err != nil {
			t.Error(err)
		}
	}
	j, _, dst := overwrite(t, d, engine.JobCopy)
	if got := contents(t, dst); !slices.Equal(got, []string{"new", "theirs"}) {
		t.Errorf("the destination holds %q", got)
	}
	if len(j.Notes) != 1 || !strings.Contains(j.Notes[0], engine.TempPrefix) {
		t.Errorf("notes %v", j.Notes)
	}
}

// Without an exchange, a file the user chose that is gone by the time it
// is to be moved away fails with that said, and the copy is not left.
func TestChosenFileGoneWithoutExchange(t *testing.T) {
	src, dst := dirs(t)
	write(t, filepath.Join(src, "a"), "new")
	write(t, filepath.Join(dst, "a"), "old")
	d := &disk{noExchange: true}
	d.beforeExchange = func(_, b string) {
		if err := os.Remove(b); err != nil {
			t.Error(err)
		}
	}
	j := run(t, d, engine.JobSpec{Kind: engine.JobCopy, Sources: []string{filepath.Join(src, "a")}, Dest: dst}, func(engine.Question) engine.Answer { return engine.Overwrite })
	if len(j.Failed) != 1 || !strings.Contains(failed(j), "gone since") {
		t.Errorf("failed %s", failed(j))
	}
	if l := left(t, dst); len(l) > 0 {
		t.Errorf("left: %v", l)
	}
}

// Without an exchange, a file the user chose that cannot be moved away is
// not replaced.
func TestChosenFileStuckWithoutExchange(t *testing.T) {
	j, _, dst := overwrite(t, &disk{noExchange: true, commitErr: toOld(iofs.ErrPermission)}, engine.JobCopy)
	if len(j.Failed) != 1 {
		t.Errorf("failed %s", failed(j))
	}
	if got := contents(t, dst); !slices.Equal(got, []string{"old"}) {
		t.Errorf("the destination holds %q", got)
	}
}

// Without an exchange, when the copy cannot take the name once the file
// chosen is moved away, that file gets its name back; on a network volume
// where it is not known whether the copy took it, both are kept and told
// of.
func TestCopyCannotTakeTheName(t *testing.T) {
	j, _, dst := overwrite(t, &disk{noExchange: true, commitErr: toName(iofs.ErrPermission)}, engine.JobCopy)
	if len(j.Failed) != 1 {
		t.Errorf("failed %s", failed(j))
	}
	if read(t, filepath.Join(dst, "a")) != "old" || len(left(t, dst)) > 0 {
		t.Errorf("the destination holds %q, left %v", contents(t, dst), left(t, dst))
	}

	j, _, dst = overwrite(t, &disk{noExchange: true, network: true, commitErr: toName(model.ErrMaybeDone)}, engine.JobCopy)
	if j.State != engine.JobUnsure {
		t.Fatalf("state %v", j.State)
	}
	if got := contents(t, dst); !slices.Equal(got, []string{"new", "old"}) {
		t.Errorf("the destination holds %q", got)
	}
	if len(j.Notes) == 0 || !strings.Contains(j.Notes[0], engine.OldPrefix) {
		t.Errorf("notes %v", j.Notes)
	}
}

// When the file chosen cannot get its name back either, where it is is
// told.
func TestPutBackFails(t *testing.T) {
	d := &disk{noExchange: true}
	d.commitErr = func(_, to string) error {
		if filepath.Base(to) == "a" {
			return &os.LinkError{Op: "rename", New: to, Err: iofs.ErrPermission}
		}
		return nil
	}
	j, _, dst := overwrite(t, d, engine.JobCopy)
	if got := contents(t, dst); !slices.Contains(got, "old") {
		t.Errorf("the file chosen is lost: %q", got)
	}
	if !slices.ContainsFunc(j.Notes, func(n string) bool { return strings.Contains(n, engine.OldPrefix) }) {
		t.Errorf("notes %v", j.Notes)
	}
}

// What the job cannot remove after it is told: the file replaced, a
// temporary file.
func TestLeftoversAreToldOf(t *testing.T) {
	refuse := func(prefix string) func(string) error {
		return func(p string) error {
			if strings.HasPrefix(filepath.Base(p), prefix) {
				return &os.PathError{Op: "remove", Path: p, Err: iofs.ErrPermission}
			}
			return nil
		}
	}
	for _, c := range []struct {
		name   string
		d      *disk
		prefix string
	}{
		{"the file replaced, no exchange", &disk{noExchange: true, removeErr: refuse(engine.OldPrefix)}, engine.OldPrefix},
		{"the file swapped out", &disk{removeErr: refuse(engine.TempPrefix)}, engine.TempPrefix},
	} {
		j, _, dst := overwrite(t, c.d, engine.JobCopy)
		if read(t, filepath.Join(dst, "a")) != "new" {
			t.Errorf("%s: not replaced", c.name)
		}
		if len(j.Notes) != 1 || !strings.Contains(j.Notes[0], c.prefix) {
			t.Errorf("%s: notes %v", c.name, j.Notes)
		}
	}
}

// A job that ends reads again the directories it changed that are shown,
// without waiting for a watch or a poll to tell of the change.
func TestAnEndedJobRereadsWhatItChanged(t *testing.T) {
	src, dst := dirs(t)
	write(t, filepath.Join(src, "a"), "a")
	never := func(time.Duration) (<-chan time.Time, func()) { return nil, func() {} }
	e := engine.New(&disk{noWatch: true}, engine.Options{Run: "test", Ticker: never})
	t.Cleanup(e.Close)
	const v engine.View = 1
	listing := func(want bool) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case ev := <-e.Events():
				if ev.Job != nil || ev.View != v || ev.Listing.Partial {
					continue
				}
				has := slices.ContainsFunc(ev.Listing.Entries, func(en model.Entry) bool { return en.Name == "a" })
				if has == want {
					return
				}
			case <-timeout:
				t.Fatalf("no listing with a there: %v", want)
			}
		}
	}
	e.Open(v, dst)
	listing(false)
	e.Start(engine.JobSpec{Kind: engine.JobCopy, Sources: []string{filepath.Join(src, "a")}, Dest: dst})
	listing(true)
}

// A job that ends lets its context go: it is not kept until tfx quits.
func TestAnEndedJobLetsItsContextGo(t *testing.T) {
	src, dst := dirs(t)
	write(t, filepath.Join(src, "a"), "a")
	d := &disk{}
	j := run(t, d, engine.JobSpec{Kind: engine.JobCopy, Sources: []string{filepath.Join(src, "a")}, Dest: dst}, nil)
	if j.State != engine.JobDone {
		t.Fatalf("state %v, failed %s", j.State, failed(j))
	}
	d.mu.Lock()
	ctx := d.copyCtx
	d.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Error("the context of an ended job is not cancelled")
	}
}

// A job that ends reads again the directories shown under the ones it
// changed too: a directory copied onto one open in a tree changes what is
// in it.
func TestAnEndedJobRereadsWhatIsUnderWhatItChanged(t *testing.T) {
	src, dst := dirs(t)
	write(t, filepath.Join(src, "d", "f"), "f")
	if err := os.Mkdir(filepath.Join(dst, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	never := func(time.Duration) (<-chan time.Time, func()) { return nil, func() {} }
	e := engine.New(&disk{noWatch: true}, engine.Options{Run: "test", Ticker: never})
	t.Cleanup(e.Close)
	const v engine.View = 1
	e.Open(v, filepath.Join(dst, "d"))
	timeout := time.After(5 * time.Second)
	listed := false
	for {
		select {
		case ev := <-e.Events():
			if ev.Job != nil || ev.View != v || ev.Listing.Partial {
				continue
			}
			if !listed {
				listed = true
				e.Start(engine.JobSpec{Kind: engine.JobCopy, Sources: []string{filepath.Join(src, "d")}, Dest: dst})
				continue
			}
			if slices.ContainsFunc(ev.Listing.Entries, func(en model.Entry) bool { return en.Name == "f" }) {
				return
			}
		case <-timeout:
			t.Fatal("the directory under the destination was not read again")
		}
	}
}
