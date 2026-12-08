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
	"regexp"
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
// error is an *ExitError when the program ran.
func Run(ctx context.Context, args []string) error {
	_, err := run(ctx, "", args)
	return err
}

func run(ctx context.Context, dir string, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	ownGroup(cmd)
	var stdout tail
	var stderr kept
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// ErrWaitDelay is a command that ended well and left a program
	// holding its output.
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return "", failed(args[0], err, &stderr)
	}
	return strings.TrimSpace(lastLine(stdout.String())), nil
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
// error is an *ExitError when the program ran.
func Stream(ctx context.Context, args []string, sep byte, found func(items []string)) error {
	if len(args) == 0 {
		return errors.New("no command is set")
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	ownGroup(cmd)
	var stderr kept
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
		return failed(args[0], err, &stderr)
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

// tailSize is how much of a program's output is kept from its end, and
// headSize from its start. They are constants: what a program says of a
// failure fits in them, and they bound the memory, not a taste.
const (
	tailSize = 4 << 10
	headSize = 4 << 10
)

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > tailSize {
		t.b = append(t.b[:0], t.b[len(t.b)-tailSize:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.b) }

// kept keeps the start and the end of what is written to it: a program
// may say why it failed at the start of a long output, as an uncaught
// Objective-C exception does before its stack, or at the end, as most do.
type kept struct {
	head []byte
	tail tail
	// cut says that something between head and tail was not kept.
	cut bool
}

func (k *kept) Write(p []byte) (int, error) {
	n := len(p)
	if room := headSize - len(k.head); room > 0 {
		take := min(room, len(p))
		k.head = append(k.head, p[:take]...)
		p = p[take:]
	}
	if len(p) > 0 {
		k.cut = k.cut || len(k.tail.b)+len(p) > tailSize
		_, _ = k.tail.Write(p) // a tail never fails to keep what it is given
	}
	return n, nil
}

// lines are the lines kept, not empty, from the start then from the end.
// gap says that lines were left out between the two.
func (k *kept) lines() (head, tail []string, gap bool) {
	if len(k.tail.b) == 0 {
		return nonEmpty(string(k.head)), nil, false
	}
	h, t := string(k.head), string(k.tail.b)
	if !k.cut {
		return nonEmpty(h + t), nil, false
	}
	// A line cut where the head ends, or where the kept tail starts, is
	// left out, unless it is all that was kept of that part.
	if i := strings.LastIndexByte(h, '\n'); i >= 0 {
		h = h[:i]
	}
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = t[i+1:]
	}
	return nonEmpty(h), nonEmpty(t), true
}

func nonEmpty(s string) []string {
	var out []string
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimRight(l, " \t\r"); strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func lastLine(s string) string {
	ls := nonEmpty(s)
	if len(ls) == 0 {
		return ""
	}
	return ls[len(ls)-1]
}

// ExitError is a program that failed, with what it said of it on stderr.
type ExitError struct {
	// Program is the program run, and Err how it ended.
	Program string
	Err     error
	// Reason is the line of stderr that says why it failed: the reason of
	// an uncaught exception when there is one, else the last line. Empty
	// when it wrote nothing.
	Reason string
	// Stderr are the lines of stderr kept to read again, a few: the line
	// with the reason, and the last ones. A line "…" stands for those left
	// out.
	Stderr []string
}

func (e *ExitError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("%s: %v", e.Program, e.Err)
	}
	return fmt.Sprintf("%s: %v: %s", e.Program, e.Err, e.Reason)
}

func (e *ExitError) Unwrap() error { return e.Err }

// StderrLines are the lines of stderr kept, for the log.
func (e *ExitError) StderrLines() []string { return e.Stderr }

// stderrLast is how many of the last lines of stderr an ExitError keeps,
// and reasonMax how many characters of a reason it says. They are
// constants: they bound a line of the log, not a taste.
const (
	stderrLast = 3
	reasonMax  = 300
)

// exceptionReason is the reason an uncaught Objective-C exception gives,
// as the runtime writes it.
var exceptionReason = regexp.MustCompile(`reason: '(.*)'`)

// failed is the error of program, which ended with err after writing
// stderr.
func failed(program string, err error, stderr *kept) *ExitError {
	e := &ExitError{Program: program, Err: err}
	head, tail, gap := stderr.lines()
	// seq is the lines kept in order, with an empty string where lines
	// were left out between the start and the end.
	seq := slices.Clone(head)
	if gap {
		seq = append(seq, "")
	}
	seq = append(seq, tail...)
	var real []int
	for i, l := range seq {
		if l != "" {
			real = append(real, i)
		}
	}
	if len(real) == 0 {
		return e
	}
	// The last reason given wins: an earlier one may be of a warning.
	reasonAt := -1
	for _, i := range slices.Backward(real) {
		if m := exceptionReason.FindStringSubmatch(seq[i]); m != nil {
			e.Reason, reasonAt = strings.TrimSpace(m[1]), i
			break
		}
	}
	if reasonAt < 0 {
		e.Reason = strings.TrimSpace(seq[real[len(real)-1]])
	}
	if r := []rune(e.Reason); len(r) > reasonMax {
		e.Reason = string(r[:reasonMax]) + "…"
	}
	lastAt := real[max(len(real)-stderrLast, 0)]
	if reasonAt >= 0 && reasonAt < lastAt {
		if reasonAt > 0 {
			e.Stderr = append(e.Stderr, "…")
		}
		e.Stderr = append(e.Stderr, seq[reasonAt])
		if reasonAt+1 < lastAt {
			e.Stderr = append(e.Stderr, "…")
		}
	} else if lastAt > 0 {
		e.Stderr = append(e.Stderr, "…")
	}
	for _, l := range seq[lastAt:] {
		if l == "" {
			l = "…"
		}
		e.Stderr = append(e.Stderr, l)
	}
	return e
}
