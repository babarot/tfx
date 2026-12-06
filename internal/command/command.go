// Package command runs other programs: the commands the config file names,
// such as the trash command, and the few tools tfx runs itself, such as fd
// for the finder and the system's default app. It is the one package that
// starts other programs. tfx names no trash tool, since the trash is the
// user's choice (ADR-010). A command runs without a shell, so a name with a
// space or a quote in it is one argument, as it is on disk.
package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/babarot/tfx/internal/model"
)

// PathsPlaceholder is the argument that becomes the paths, one argument
// each.
const PathsPlaceholder = "{paths}"

// argLimit is how many bytes of arguments one run is given: the paths are
// split into runs below it. The systems allow more (1 MiB on macOS, 2 MiB
// on Linux, with the environment), but Linux also caps one argument at
// 128 KiB, and the environment takes its part, so this stays well under.
const argLimit = 128 << 10

// Batches are the argument lists that run argv for paths: argv with
// PathsPlaceholder replaced by the paths, split into lists whose bytes stay
// under limit. It fails when argv has no PathsPlaceholder, or when one
// path alone does not fit.
func Batches(argv, paths []string, limit int) ([][]string, error) {
	at := slices.Index(argv, PathsPlaceholder)
	if at < 0 {
		return nil, fmt.Errorf("the command has no %s argument", PathsPlaceholder)
	}
	fixed := 0
	for i, a := range argv {
		if i != at {
			fixed += len(a) + 1
		}
	}
	var out [][]string
	var cur []string
	size := fixed
	flush := func() {
		if len(cur) == 0 {
			return
		}
		args := slices.Concat(argv[:at], cur, argv[at+1:])
		out = append(out, args)
		cur, size = nil, fixed
	}
	for _, p := range paths {
		n := len(p) + 1
		if fixed+n > limit {
			return nil, fmt.Errorf("%s: too long for one command line", p)
		}
		if size+n > limit {
			flush()
		}
		cur = append(cur, p)
		size += n
	}
	flush()
	return out, nil
}

// RunPaths runs argv for paths, in as many runs as their length needs. It
// returns an error for each run that failed, as a *model.PathsError naming
// that run's paths, joined.
func RunPaths(ctx context.Context, argv, paths []string) error {
	if len(argv) == 0 {
		return errors.New("no command is set")
	}
	batches, err := Batches(argv, paths, argLimit)
	if err != nil {
		return &model.PathsError{Paths: paths, Err: err}
	}
	var errs []error
	at := slices.Index(argv, PathsPlaceholder)
	for _, args := range batches {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		batch := args[at : len(args)-(len(argv)-at-1)]
		if err := Run(ctx, args); err != nil {
			errs = append(errs, &model.PathsError{Paths: slices.Clone(batch), Err: err})
		}
	}
	return errors.Join(errs...)
}

// Run runs args, the program then its arguments, and waits for it. Its
// error says the last lines the program wrote to stderr.
func Run(ctx context.Context, args []string) error {
	_, err := run(ctx, "", args)
	return err
}

func run(ctx context.Context, dir string, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	ownGroup(cmd)
	var stdout, stderr tail
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// ErrWaitDelay is a command that ended well and left a program
	// holding its output.
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if msg := lastLines(stderr.String(), 3); msg != "" {
			return "", fmt.Errorf("%s: %w: %s", args[0], err, msg)
		}
		return "", fmt.Errorf("%s: %w", args[0], err)
	}
	return strings.TrimSpace(lastLines(stdout.String(), 1)), nil
}

// Found reports whether the program named name is on the PATH.
func Found(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// Stream runs args, the program then its arguments, and gives found what
// it writes to its output, as items separated by sep, in the order
// written, as they come: the items of each read at once. An item cut by a
// read is given whole with the next. Stopping ctx stops the program with
// everything it started, as for every program run in the background. Its
// error says the last lines the program wrote to stderr.
func Stream(ctx context.Context, args []string, sep byte, found func(items []string)) error {
	if len(args) == 0 {
		return errors.New("no command is set")
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	ownGroup(cmd)
	var stderr tail
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("%s: %w", args[0], err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", args[0], err)
	}
	buf := make([]byte, streamRead)
	var rest []byte
	for {
		n, rerr := out.Read(buf)
		if n > 0 {
			data := append(rest, buf[:n]...)
			last := bytes.LastIndexByte(data, sep)
			if last >= 0 {
				var items []string
				for item := range bytes.SplitSeq(data[:last], []byte{sep}) {
					if len(item) > 0 {
						items = append(items, string(item))
					}
				}
				if len(items) > 0 {
					found(items)
				}
			}
			rest = append([]byte(nil), data[last+1:]...)
		}
		if rerr != nil {
			break
		}
	}
	if len(rest) > 0 {
		found([]string{string(rest)})
	}
	// The output is read to its end, as Wait needs.
	if err := cmd.Wait(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if msg := lastLines(stderr.String(), 3); msg != "" {
			return fmt.Errorf("%s: %w: %s", args[0], err, msg)
		}
		return fmt.Errorf("%s: %w", args[0], err)
	}
	return nil
}

// streamRead is how much of a program's output Stream reads at once.
const streamRead = 64 << 10

// ownGroup runs cmd in a process group of its own, which stopping it
// kills whole: a program that started others in the background ("worker &
// wait") does not leave them changing files after tfx stopped it. A program
// that ends with something still holding its output (a "sleep 100 &") is
// not waited for past waitDelay.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = waitDelay
}

const waitDelay = time.Second

// tail keeps the last bytes written to it, so that a program that writes
// much takes no more memory for it.
type tail struct{ b []byte }

const tailSize = 4 << 10

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > tailSize {
		t.b = append(t.b[:0], t.b[len(t.b)-tailSize:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.b) }

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}
