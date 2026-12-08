package command

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
)

// Vars are what the placeholders of a command of the config file's
// [[actions]] become.
type Vars struct {
	// Paths are the files acted on: the marked ones, or the one under
	// the cursor.
	Paths []string
	// Dir is the directory the command runs in: that of the files acted
	// on, or the active pane's. Other is the directory of the other pane.
	Dir, Other string
	// Line is the line to open the file at, counted from 1; 0 is 1.
	Line int
}

var placeholder = regexp.MustCompile(`\{(path|name|dir|other|line)\}`)

// Expand is argv with its placeholders replaced: {paths}, an argument on
// its own, by the paths, one argument each; {path} and {name}, the path and
// the name of the one file acted on; {dir}, the directory the command runs
// in, and {other}, the other pane's; {line}, the line to open the file at. What a path holds is not read again, so a file named {dir}
// stays as it is. It fails for {path} or {name} with more than one file,
// and when the arguments are longer than a run is given: run in parts, the
// command would do something else.
func Expand(argv []string, v Vars) ([]string, error) {
	if len(argv) == 0 {
		return nil, errors.New("no command is set")
	}
	var out []string
	size := 0
	for _, arg := range argv {
		if arg == PathsPlaceholder {
			out = append(out, v.Paths...)
			for _, p := range v.Paths {
				size += len(p) + 1
			}
			continue
		}
		var err error
		arg = placeholder.ReplaceAllStringFunc(arg, func(p string) string {
			switch p {
			case "{dir}":
				return v.Dir
			case "{other}":
				return v.Other
			case "{line}":
				return strconv.Itoa(max(v.Line, 1))
			}
			if len(v.Paths) != 1 {
				err = fmt.Errorf("%s is one file, and %d are marked", p, len(v.Paths))
				return p
			}
			if p == "{name}" {
				return filepath.Base(v.Paths[0])
			}
			return v.Paths[0]
		})
		if err != nil {
			return nil, err
		}
		out = append(out, arg)
		size += len(arg) + 1
	}
	if size > argLimit {
		return nil, fmt.Errorf("the arguments are %d KiB, more than the %d KiB a command is given; run in parts, it would do something else", size>>10, argLimit>>10)
	}
	return out, nil
}

// RunIn runs args in dir as Run does, and returns the last line the
// program wrote to stdout.
func RunIn(ctx context.Context, dir string, args []string) (string, error) {
	return run(ctx, dir, args)
}

// Terminal is a program that is given the terminal until it ends, such as
// an editor: Bubble Tea's Exec takes it, and gives it the terminal's input
// and output.
type Terminal struct{ cmd *exec.Cmd }

// NewTerminal is args, the program then its arguments, to run in dir.
func NewTerminal(dir string, args []string) *Terminal {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	return &Terminal{cmd: cmd}
}

func (t *Terminal) Run() error {
	if err := t.cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", t.cmd.Args[0], err)
	}
	return nil
}
func (t *Terminal) SetStdin(r io.Reader)  { t.cmd.Stdin = r }
func (t *Terminal) SetStdout(w io.Writer) { t.cmd.Stdout = w }
func (t *Terminal) SetStderr(w io.Writer) { t.cmd.Stderr = w }

// quickLookScript shows the files it is given in the Quick Look panel,
// run by osascript as JavaScript.
//
//go:embed quicklook.js
var quickLookScript string

// QuickLook shows paths in macOS's Quick Look and returns when its window
// is closed. Stopping ctx stops it with everything it started, as for
// every program run in the background.
//
// It calls the Quick Look panel through osascript rather than running
// qlmanage, which is a tool for debugging Quick Look: on macOS 27 it
// aborts on every movie, while the panel shows them.
func QuickLook(ctx context.Context, paths []string) error {
	args, err := Expand([]string{"osascript", "-l", "JavaScript", PathsPlaceholder}, Vars{Paths: paths})
	if err != nil {
		return err
	}
	// The script goes in after the placeholders are replaced, so that
	// nothing in it is read as one.
	args = slices.Insert(args, 3, "-e", quickLookScript)
	return Run(ctx, args)
}
