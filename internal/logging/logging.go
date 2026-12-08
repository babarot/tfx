// Package logging makes the logger tfx writes its log file with: JSON lines
// through log/slog, to a file under the state directory, never to the
// terminal the TUI draws on.
//
// The logger is made once, in the app package, and passed down; packages add
// what they know with With (an operation, a job, a directory) and never keep
// a logger of their own in a package variable.
package logging

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// Attribute keys every package uses, so a log line can be searched by them.
const (
	// KeyRun is the run's ID, made at each start. It is also part of the
	// names of the temporary files tfx writes, so a file left by an earlier
	// run is never taken for one of this run's.
	KeyRun     = "run"
	KeyVersion = "version"
	// KeyOp is a file operation (copy, move, trash, delete, rename,
	// mkdir), KeyJob the job it is part of.
	KeyOp  = "op"
	KeyJob = "job"
	// KeyPaths are the paths an operation acted on, KeyTo where it put
	// them, KeyDir a directory read.
	KeyPaths = "paths"
	KeyTo    = "to"
	KeyDir   = "dir"
	// KeyVolume is a mounted volume, KeyFS its file system type.
	KeyVolume = "volume"
	KeyFS     = "fs"
	// KeyEntries is how many entries a directory read returned.
	KeyEntries    = "entries"
	KeyDurationMS = "duration_ms"
	// KeyErr is what went wrong, in one line; KeyStderr the lines a
	// program that failed wrote to stderr, a few, one a line.
	KeyErr    = "err"
	KeyStderr = "stderr"
)

// Stderr is the attribute of the lines err says a program wrote to
// stderr, or none, which slog leaves out, when it says none. An error
// tells them by a method StderrLines, as the command package's do.
func Stderr(err error) slog.Attr {
	var s interface{ StderrLines() []string }
	if !errors.As(err, &s) || len(s.StderrLines()) == 0 {
		return slog.Attr{}
	}
	return slog.String(KeyStderr, strings.Join(s.StderrLines(), "\n"))
}

// Rotation defaults: the file is moved aside when it is over MaxSize at
// startup, and Keep old files are kept.
const (
	DefaultMaxSize = 10 << 20
	DefaultKeep    = 3
)

// DefaultPath is where the log file goes: $XDG_STATE_HOME/tfx/logs, or
// ~/.local/state/tfx/logs.
func DefaultPath() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "tfx", "logs", "tfx.log")
}

// ParseLevel reads a level as written in the config file or the
// environment: debug, info, warn or error.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info", "":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return slog.LevelInfo, fmt.Errorf("%q is not a log level: debug, info, warn or error", s)
}

// Options say where and what to log.
type Options struct {
	// Path is the log file; DefaultPath when empty.
	Path string
	// Level can be a *slog.LevelVar, to change it after the file is open.
	Level slog.Leveler
	// MaxSize and Keep control rotation at startup; the defaults when zero.
	MaxSize int64
	Keep    int
	// Records, when set, keeps what is written to the file in memory too,
	// at the same level.
	Records *Records
}

// Open rotates the log file if it has grown past MaxSize, opens it for
// appending, and returns a logger writing JSON lines to it. Closing the
// returned closer closes the file.
func Open(o Options) (*slog.Logger, io.Closer, error) {
	if o.Path == "" {
		o.Path = DefaultPath()
	}
	if o.MaxSize <= 0 {
		o.MaxSize = DefaultMaxSize
	}
	if o.Keep <= 0 {
		o.Keep = DefaultKeep
	}
	if err := os.MkdirAll(filepath.Dir(o.Path), 0o755); err != nil {
		return nil, nil, err
	}
	if err := rotate(o.Path, o.MaxSize, o.Keep); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(o.Path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if o.Records != nil {
		return slog.New(slog.NewMultiHandler(jsonHandler(f, o.Level), o.Records.Handler(o.Level))), f, nil
	}
	return New(f, o.Level), f, nil
}

// New returns a logger writing JSON lines to w at level and above. Tests
// pass a buffer.
func New(w io.Writer, level slog.Leveler) *slog.Logger {
	return slog.New(jsonHandler(w, level))
}

func jsonHandler(w io.Writer, level slog.Leveler) slog.Handler {
	return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})
}

// Discard is a logger that writes nothing, for code run without one.
func Discard() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

// rotate moves path to path.1, path.1 to path.2 and so on, dropping the
// oldest beyond keep, when path is larger than max.
func rotate(path string, max int64, keep int) error {
	fi, err := os.Stat(path)
	if err != nil || fi.Size() <= max {
		return nil
	}
	old := func(n int) string { return fmt.Sprintf("%s.%d", path, n) }
	if err := os.Remove(old(keep)); err != nil && !os.IsNotExist(err) {
		return err
	}
	for n := keep - 1; n >= 1; n-- {
		if err := os.Rename(old(n), old(n+1)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Rename(path, old(1))
}

// NewID returns a short random ID, for a run, an operation or a job.
func NewID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(b[:])
}
