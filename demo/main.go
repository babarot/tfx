// Command demo runs tfx on a made-up home directory, for recording the
// README's screen with VHS (demo/demo.tape): the real screen and engine,
// on files written to a new temporary directory and shown at /home/demo,
// at a fixed time. Nothing outside that directory is read or changed.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/babarot/tfx/demo/internal/recording"
	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/tui"
	"github.com/babarot/tfx/internal/tui/keymap"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := os.MkdirTemp("", "tfx-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	if err := recording.Write(root); err != nil {
		return err
	}
	// The clock moves from the demo's time as the real one does.
	start := time.Now()
	now := func() time.Time { return recording.Clock.Add(time.Since(start)) }
	// The log goes only to the screen's log area.
	recs := logging.NewRecords(0, now)
	log := slog.New(recs.Handler(slog.LevelInfo))
	fsys := recording.FS{Root: root, Now: now}
	eng := engine.New(fsys, engine.Options{Log: log, Trash: fsys.Trash})
	defer eng.Close()
	// A closed terminal ends the screen as q does, so that the directory
	// is removed.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP)
	defer stop()
	return tui.Run(ctx, eng, keymap.Default(), log, tui.Settings{
		Dir:      recording.Home + "/src/garden",
		Home:     recording.Home,
		Trash:    []string{"trash"},
		Records:  recs,
		Location: time.UTC,
		Now:      now,
		// As the config file has them by default.
		TabNumbers: true,
		NewTabDir:  tui.NewTabCurrent,
		Sort:       tui.DefaultSort,
		LogRows:    4,
	})
}
