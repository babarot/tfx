// Package app puts tfx together: it reads the flags and the config file,
// opens the log, makes the keymap and the engine, and starts the screen. Nothing below it
// reads flags or the environment, or keeps state in a package variable;
// what each part needs is made here and passed down.
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/babarot/tfx/internal/command"
	"github.com/babarot/tfx/internal/config"
	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/migemo"
	"github.com/babarot/tfx/internal/store"
	"github.com/babarot/tfx/internal/tui"
	"github.com/babarot/tfx/internal/tui/keymap"
	"github.com/babarot/tfx/internal/version"
)

// LevelEnv names the environment variable that sets the log level, below
// --debug and above the config file.
const LevelEnv = "TFX_LOG_LEVEL"

const usage = `tfx is a two-pane file manager for the terminal.

Usage:
  tfx [flags] [directory]
  tfx config reference    print every setting at its default

Config: %s
Log:    %s

Flags:
`

// Run runs tfx with args, the command line without the program's name, and
// returns the exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tfx", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), usage, config.TildePath(config.Path()), config.TildePath(logging.DefaultPath()))
		fs.PrintDefaults()
	}
	debug := fs.Bool("debug", false, "log at debug level (also "+LevelEnv+"=debug)")
	cfgPath := fs.String("config", config.Path(), "the config file")
	showVersion := fs.Bool("version", false, "print the version")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, "tfx", version.Version)
		return 0
	}
	if fs.Arg(0) == "config" {
		return configCommand(fs.Args()[1:], stdout, stderr)
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, "tfx: one directory at most")
		return 2
	}
	return start(fs.Arg(0), *cfgPath, *debug, stderr)
}

// configCommand runs tfx config: only reference so far.
func configCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "reference" {
		fmt.Fprintln(stderr, "tfx: usage: tfx config reference")
		return 2
	}
	fmt.Fprint(stdout, config.Manual(KeysManual()))
	return 0
}

// start opens the log, reads the config file and runs the screen.
func start(dir, cfgPath string, debug bool, stderr io.Writer) int {
	level := new(slog.LevelVar)
	recs := logging.NewRecords(0, nil)
	log, closeLog, err := logging.Open(logging.Options{Level: level, Records: recs})
	if err != nil {
		fmt.Fprintf(stderr, "tfx: open the log file: %v\n", err)
		return 1
	}
	defer closeLog.Close()
	run := logging.NewID()
	log = log.With(logging.KeyRun, run)

	cfg, km, err := setup(cfgPath, debug, os.Getenv(LevelEnv), level, log)
	if err != nil {
		log.Error("setup failed", logging.KeyErr, err.Error())
		fmt.Fprintln(stderr, err)
		return 1
	}
	dir, err = startDir(dir)
	if err != nil {
		fmt.Fprintf(stderr, "tfx: %v\n", err)
		return 1
	}
	log.Info("start", logging.KeyVersion, version.Version, "config", cfgPath, logging.KeyDir, dir, "log_level", level.Level().String())
	home, _ := os.UserHomeDir()
	opt := engine.Options{Log: log, Run: run}
	if trash := cfg.Trash.Command; len(trash) > 0 {
		opt.Trash = func(ctx context.Context, paths []string) error {
			return command.RunPaths(ctx, trash, paths)
		}
	}
	finder := command.Found(fdProgram)
	if finder {
		args := cfg.Finder.Args
		opt.Find = func(ctx context.Context, dir string, hidden bool, found func([]string)) error {
			return command.Stream(ctx, fdCommand(args, dir, hidden), 0, found)
		}
	}
	afs := &archiveFS{}
	afs.zips.Read = func(path string, skipped int) {
		if skipped > 0 {
			log.Warn("entries of a zip left out: absolute, going up out of it, or a second of a name", logging.KeyPaths, path, "skipped", skipped)
		}
	}
	eng := engine.New(afs, opt)
	defer eng.Close()
	layoutPath := store.LayoutPath()
	layout, lerr := store.LoadLayout(layoutPath)
	if lerr != nil {
		log.Warn("the layout kept is not read; the default is used", logging.KeyErr, lerr.Error())
	}
	set := screenSettings(cfg, dir, home, os.Getenv)
	set.Layout = tui.Layout{Left: layout.Left, Split: layout.Split}
	set.SaveLayout = func(l tui.Layout) error {
		return store.SaveLayout(layoutPath, store.Layout{Left: l.Left, Split: l.Split})
	}
	placesPath := store.PlacesPath()
	places, dropped, perr := store.LoadPlaces(placesPath)
	switch {
	case perr != nil:
		log.Warn("the places kept are not read; none are shown", logging.KeyErr, perr.Error())
	case dropped > 0:
		log.Warn("places kept that are not absolute paths, or come twice, are left out", "path", placesPath, "dropped", dropped)
	}
	set.Places = places
	set.SavePlaces = func(ps []string) error {
		if perr != nil {
			// A file not read is not written over: what it holds may
			// still be read once mended.
			return fmt.Errorf("%s was not read at start: %w", placesPath, perr)
		}
		return store.SavePlaces(placesPath, ps)
	}
	set.Records, set.Run, set.Finder = recs, run, finder
	err = tui.Run(context.Background(), eng, km, log, set)
	if err != nil {
		log.Error("the screen stopped", logging.KeyErr, err.Error())
		fmt.Fprintf(stderr, "tfx: %v\n", err)
		return 1
	}
	log.Info("quit")
	return 0
}

// screenSettings are the settings of the screen that come from the config
// file and the environment, tfx started in dir.
func screenSettings(cfg config.File, dir, home string, getenv func(string) string) tui.Settings {
	return tui.Settings{
		ThemeDark: cfg.Theme.Dark, ThemeLight: cfg.Theme.Light,
		Dir: dir, Home: home, Trash: cfg.Trash.Command, BulkRename: cfg.Rename.BulkCommand,
		PreviewSplit: cfg.Preview.Position == "split",
		TabNumbers:   cfg.Tabs.ShowNumbers,
		NewTabDir:    cfg.Tabs.NewDir,
		Migemo:       migemoLoader(cfg.Search.MigemoDict, home),
		Actions:      tuiActions(cfg.Actions),
		Sort:         tui.Sort{By: cfg.Pane.Sort, Reverse: cfg.Pane.SortReverse, DirsFirst: cfg.Pane.DirsFirst},
		ShowHidden:   cfg.Pane.ShowHidden,
		Tree:         cfg.Pane.View == "tree",
		LogRows:      logRows(cfg.Log.Rows),
		LineNumbers:  cfg.Viewer.LineNumbers,
		Editor:       editor(cfg.Programs.Editor, getenv),
		Open:         opener(cfg.Programs.Open, runtime.GOOS),
		QuickLook:    quickLook(runtime.GOOS),
		// WezTerm answers the kitty graphics query but does not draw the
		// placeholders; a multiplexer may set TERM_PROGRAM to itself.
		NoPlaceholders: getenv("TERM_PROGRAM") == "WezTerm" || getenv("WEZTERM_PANE") != "",
	}
}

// fdProgram is the program the finder runs.
const fdProgram = "fd"

// fdCommand is the fd command that lists everything under dir for the
// finder: files and directories, the hidden ones among them when hidden is
// set, each path ended by a NUL and a directory's by a slash too (fd 10
// and later), with no color. args are the user's, put before tfx's own so
// that, where fd takes an option twice, tfx's wins; the config file
// refuses those that would change what fd prints.
func fdCommand(args []string, dir string, hidden bool) []string {
	argv := append([]string{fdProgram}, args...)
	argv = append(argv, "--color", "never", "--print0", "--type", "f", "--type", "d")
	if hidden {
		argv = append(argv, "--hidden")
	}
	return append(argv, ".", dir)
}

// setup reads the config file at path, makes the keymap from it, and sets
// level: debug wins, then env (TFX_LOG_LEVEL), then the file.
//
// At the default path a missing file is written with no setting in it, and
// tfx starts with the defaults when it cannot be written: tfx needs no file
// to run. A path given with --config must hold a file, so that a mistyped
// one does not start tfx quietly with the defaults.
func setup(path string, debug bool, env string, level *slog.LevelVar, log *slog.Logger) (config.File, keymap.Map, error) {
	if path == config.Path() {
		if err := config.WriteTemplate(path); err != nil {
			log.Warn("could not write the config file", "path", path, logging.KeyErr, err.Error())
		}
	} else if _, err := os.Stat(path); err != nil {
		return config.File{}, keymap.Map{}, fmt.Errorf("tfx: --config: %w", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		return config.File{}, keymap.Map{}, err
	}
	km, ps := keys(cfg.Keys)
	if len(ps) == 0 {
		ps = actionKeys(cfg.Actions, km)
	}
	if len(ps) > 0 {
		return config.File{}, keymap.Map{}, config.Report(path, ps)
	}
	l, err := logLevel(debug, env, cfg.Log.Level)
	if err != nil {
		return config.File{}, keymap.Map{}, err
	}
	level.Set(l)
	return cfg, km, nil
}

// logLevel is the log level: debug wins, then env, then the file's.
func logLevel(debug bool, env, file string) (slog.Level, error) {
	if debug {
		return slog.LevelDebug, nil
	}
	if strings.TrimSpace(env) != "" {
		l, err := logging.ParseLevel(env)
		if err != nil {
			return 0, fmt.Errorf("tfx: %s: %w", LevelEnv, err)
		}
		return l, nil
	}
	return logging.ParseLevel(file)
}

// keys makes the keymap from what [keys] sets, every mistake as a problem
// of the config file.
func keys(set map[string]config.KeyList) (keymap.Map, config.Problems) {
	var ps config.Problems
	keys := map[string][]string{}
	for name, kl := range set {
		if kl.Err != nil {
			ps = append(ps, config.Problem{Key: []string{"keys", name}, Index: -1, Message: fmt.Sprintf("keys.%s %v", name, kl.Err)})
			continue
		}
		keys[name] = kl.Keys
	}
	km, kps := keymap.Apply(keymap.Default(), keys)
	for _, p := range kps {
		ps = append(ps, config.Problem{Key: []string{"keys", p.Action}, Index: p.Index, AtKey: p.AtKey, Message: p.Message})
	}
	if len(ps) > 0 {
		return keymap.Map{}, ps
	}
	return km, nil
}

// actionKeys are the mistakes in the keys of [[actions]]: a key no key
// press is read as, and a key a pane already reads, for an action of tfx's
// or an earlier one of the file.
func actionKeys(as []config.Action, km keymap.Map) config.Problems {
	var ps config.Problems
	owner := map[string]string{}
	for i, a := range as {
		if a.Key == "" {
			continue
		}
		at := func(format string, args ...any) {
			ps = append(ps, config.Problem{Key: []string{"actions", "key"}, Element: i + 1, Index: -1, Message: "actions.key: " + fmt.Sprintf(format, args...)})
		}
		if err := keymap.CheckKey(a.Key); err != nil {
			at("%v", err)
		} else if b, ok := km.InPane(a.Key); ok {
			at("%q is also %s's key; set keys.%s to another key, or [] to free it", a.Key, b, b)
		} else if name, ok := owner[a.Key]; ok {
			at("%q is also the key of %q", a.Key, name)
		} else {
			owner[a.Key] = a.Name
		}
	}
	return ps
}

// tuiActions are the actions of the config file as the screen takes them.
func tuiActions(as []config.Action) []tui.Action {
	out := make([]tui.Action, len(as))
	for i, a := range as {
		out[i] = tui.Action{Key: a.Key, Name: a.Name, Run: a.Run, Interactive: a.Interactive, Confirm: a.Confirm}
	}
	return out
}

// editor is the editor: set, [programs] editor, or with none set $VISUAL
// or $EDITOR as its words, as a shell would split a plain one, or vi when
// neither is set. The paths go at the end when it has neither {paths} nor
// {path}.
func editor(set []string, getenv func(string) string) []string {
	if len(set) > 0 {
		return withPaths(set)
	}
	for _, env := range []string{"VISUAL", "EDITOR"} {
		if f := strings.Fields(getenv(env)); len(f) > 0 {
			return withPaths(f)
		}
	}
	return withPaths([]string{"vi"})
}

// opener is the program that opens a file with its app: set, [programs]
// open, or with none set the default app of goos; none when goos has no
// way to. The path goes at the end when it has neither {paths} nor {path}.
func opener(set []string, goos string) []string {
	if len(set) > 0 {
		return withPaths(set)
	}
	switch goos {
	case "darwin":
		return withPaths([]string{"open"})
	case "linux", "freebsd", "openbsd", "netbsd":
		return withPaths([]string{"xdg-open"})
	}
	return nil
}

// logRows is [log] rows as the screen takes it: unset, the log area takes
// its share of the screen.
func logRows(rows *int) int {
	if rows == nil {
		return tui.LogRowsShare
	}
	return *rows
}

// quickLook is the function that shows files in Quick Look on goos; nil
// where there is none.
func quickLook(goos string) func(ctx context.Context, paths []string) error {
	if goos != "darwin" {
		return nil
	}
	return command.QuickLook
}

// withPaths is argv with {paths} at the end, unless it already takes the
// files: with {paths}, or with {path} in an argument.
func withPaths(argv []string) []string {
	if slices.ContainsFunc(argv, func(a string) bool { return a == config.Paths || strings.Contains(a, "{path}") }) {
		return slices.Clone(argv)
	}
	return append(slices.Clone(argv), config.Paths)
}

// startDir is the directory the panes start in: dir, or the working
// directory when it is empty.
func startDir(dir string) (string, error) {
	if dir == "" {
		return os.Getwd()
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	return abs, nil
}

// scopeWords are the scopes as the manual and the reference name them.
var scopeWords = map[keymap.Scope]string{
	keymap.ScopeGlobal:   "everywhere",
	keymap.ScopeNav:      "moving, everywhere",
	keymap.ScopePane:     "in a pane",
	keymap.ScopeViewer:   "in the viewer",
	keymap.ScopePopup:    "in a popup that lists things",
	keymap.ScopeConfirm:  "in a popup that asks yes or no",
	keymap.ScopeConflict: "when a job finds a file already there",
	keymap.ScopeInput:    "in a text box",
	keymap.ScopeJobs:     "in the list of jobs",
	keymap.ScopeDrives:   "in the list of volumes",
}

// KeysManual is the [keys] part of the manual: every action at its default
// keys, commented out, scope by scope.
func KeysManual() string {
	var b strings.Builder
	scope := keymap.Scope("")
	for _, d := range keymap.Defaults {
		if d.Scope != scope {
			if scope != "" {
				b.WriteString("#\n")
			}
			scope = d.Scope
			fmt.Fprintf(&b, "# %s:\n", scopeWords[scope])
		}
		fmt.Fprintf(&b, "# %s = %s\n", d.Action, keysValue(d.Keys))
	}
	return b.String()
}

// KeysReference is the [keys] part of the reference page: every action
// with its default keys, scope by scope, as Markdown tables.
func KeysReference() string {
	var b strings.Builder
	scope := keymap.Scope("")
	for _, d := range keymap.Defaults {
		if d.Scope != scope {
			scope = d.Scope
			fmt.Fprintf(&b, "\n### %s\n\n| Action | Keys | Does |\n|---|---|---|\n", capitalize(scopeWords[scope]))
		}
		ks := make([]string, len(d.Keys))
		for i, k := range d.Keys {
			ks[i] = "`" + k + "`"
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", d.Action, strings.Join(ks, ", "), d.Help)
	}
	return strings.TrimPrefix(b.String(), "\n")
}

func keysValue(keys []string) string {
	if len(keys) == 1 {
		return fmt.Sprintf("%q", keys[0])
	}
	q := slices.Clone(keys)
	for i, k := range q {
		q[i] = fmt.Sprintf("%q", k)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// migemoLoader loads the migemo dictionary at path, with ~ for home; nil
// when it is off.
func migemoLoader(path, home string) func() (*migemo.Dict, error) {
	if path == config.Off || path == "" {
		return nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		path = filepath.Join(home, path[1:])
	}
	return func() (*migemo.Dict, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return migemo.Load(f)
	}
}
