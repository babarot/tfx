package app

import (
	"bytes"
	"flag"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/tfx/internal/command"
	"github.com/babarot/tfx/internal/config"
	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/tui"
	"github.com/babarot/tfx/internal/version"
)

var update = flag.Bool("update", false, "rewrite docs/reference/configuration.md")

const referencePath = "../../docs/reference/configuration.md"

// The reference page is made from the settings and the keymap; it is
// rewritten with -update.
func TestReference(t *testing.T) {
	want := config.Reference(KeysReference())
	if *update {
		if err := os.WriteFile(referencePath, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(referencePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("%s differs from the settings; run go test ./internal/app -run TestReference -update", referencePath)
	}
}

func TestRunCommands(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"--version"}, &out, &errOut); code != 0 || out.String() != "tfx "+version.Version+"\n" {
		t.Errorf("--version: %d %q", code, out.String())
	}
	out.Reset()
	if code := Run([]string{"config", "reference"}, &out, &errOut); code != 0 ||
		!strings.Contains(out.String(), "# [trash]") || !strings.Contains(out.String(), `# copy = "c"`) {
		t.Errorf("config reference: %d\n%s", code, out.String())
	}
	errOut.Reset()
	if code := Run([]string{"config", "show"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "tfx config reference") {
		t.Errorf("config show: %d %q", code, errOut.String())
	}
	errOut.Reset()
	if code := Run([]string{"--help"}, &out, &errOut); code != 0 || !strings.Contains(errOut.String(), "Usage:") {
		t.Errorf("--help: %d %q", code, errOut.String())
	}
	if code := Run([]string{"a", "b"}, &out, &errOut); code != 2 {
		t.Errorf("two directories: %d", code)
	}
}

// A mistake under [keys] is reported where it is in the file, as one in
// any other table is.
func TestSetupReportsKeyMistakes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	src := "[keys]\ncpoy = \"x\"\ndelete = [\"shift+d\"]\nmove = 3\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := setup(path, false, "", new(slog.LevelVar), logging.Discard())
	if err == nil {
		t.Fatal("no mistake reported")
	}
	got := strings.ReplaceAll(err.Error(), path, "config.toml")
	for _, want := range []string{
		`config.toml:2:1: keys.cpoy: "cpoy" is not an action; did you mean "copy"?`,
		`config.toml:3:11: keys.delete: "shift+d" is never read: a shifted character arrives as itself; write "D"`,
		`config.toml:4:8: keys.move must be a key or a list of keys, as strings`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("got\n%s\nwant it to contain\n%s", got, want)
		}
	}
}

func TestSetupKeysAndLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[log]\nlevel = \"warn\"\n[keys]\nquit = \"Q\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	level := new(slog.LevelVar)
	_, km, err := setup(path, false, "", level, logging.Discard())
	if err != nil {
		t.Fatal(err)
	}
	if !km.Matches("quit", "Q") || km.Matches("quit", "q") {
		t.Errorf("quit keys = %v", km.Keys("quit"))
	}
	if level.Level() != slog.LevelWarn {
		t.Errorf("level = %v, want the file's warn", level.Level())
	}
	if _, _, err := setup(path, false, "debug", level, logging.Discard()); err != nil || level.Level() != slog.LevelDebug {
		t.Errorf("%s=debug: %v, %v", LevelEnv, level.Level(), err)
	}
	if _, _, err := setup(path, true, "error", level, logging.Discard()); err != nil || level.Level() != slog.LevelDebug {
		t.Errorf("--debug over %s=error: %v, %v", LevelEnv, level.Level(), err)
	}
	if _, _, err := setup(path, false, "loud", level, logging.Discard()); err == nil || !strings.Contains(err.Error(), LevelEnv) {
		t.Errorf("a bad %s: %v", LevelEnv, err)
	}
}

// The first run writes the config file with no setting in it, at the
// default path only.
func TestSetupWritesTheFirstFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, _, err := setup(config.Path(), false, "", new(slog.LevelVar), logging.Discard()); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(config.Path()); err != nil || string(b) != config.Template {
		t.Errorf("the first file = %q, %v", b, err)
	}
	// --config's path must hold a file, and none is written there.
	other := filepath.Join(t.TempDir(), "elsewhere.toml")
	if _, _, err := setup(other, false, "", new(slog.LevelVar), logging.Discard()); err == nil || !strings.Contains(err.Error(), "--config") {
		t.Errorf("a --config path with no file: %v", err)
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Errorf("a file was written at --config's path")
	}
}

// A config directory that cannot be written leaves tfx at its defaults.
func TestSetupStartsWhenTheFirstFileCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfg, _, err := setup(config.Path(), false, "", new(slog.LevelVar), logging.Discard())
	if err != nil || cfg.Theme.Dark != config.Default().Theme.Dark {
		t.Errorf("setup = %+v, %v", cfg, err)
	}
}

func TestStartDir(t *testing.T) {
	dir := t.TempDir()
	if got, err := startDir(dir); err != nil || got != dir {
		t.Errorf("startDir(%s) = %s, %v", dir, got, err)
	}
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := startDir(file); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("a file: %v", err)
	}
	if _, err := startDir(filepath.Join(dir, "none")); err == nil {
		t.Error("a directory that is not there")
	}
}

// The key of an action may not be one a pane reads already, another
// action's, or a key no key press is read as; one freed in [keys] is fine.
func TestSetupActionKeys(t *testing.T) {
	for _, tt := range []struct{ src, want string }{
		{"[[actions]]\nkey = \"c\"\nname = \"a\"\nrun = [\"ls\"]\n", `:2:7: actions.key: "c" is also copy's key; set keys.copy to another key, or [] to free it`},
		{"[[actions]]\nkey = \"1\"\nname = \"a\"\nrun = [\"ls\"]\n", `:2:7: actions.key: "1" is also tab_1's key; set keys.tab_1 to another key, or [] to free it`},
		{"[[actions]]\nkey = \"z\"\nname = \"a\"\nrun = [\"ls\"]\n[[actions]]\nkey = \"z\"\nname = \"b\"\nrun = [\"ls\"]\n", `:6:7: actions.key: "z" is also the key of "a"`},
		{"[[actions]]\nkey = \"Ctrl+z\"\nname = \"a\"\nrun = [\"ls\"]\n", `:2:7: actions.key:`},
		{"[keys]\ncopy = \"C\"\n[[actions]]\nkey = \"c\"\nname = \"a\"\nrun = [\"ls\"]\n", ""},
	} {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(tt.src), 0o644); err != nil {
			t.Fatal(err)
		}
		_, _, err := setup(path, false, "", new(slog.LevelVar), logging.Discard())
		if tt.want == "" {
			if err != nil {
				t.Errorf("%q: %v", tt.src, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q: %v, want %q", tt.src, err, tt.want)
		}
	}
}

// The editor is the config file's, then $VISUAL, then $EDITOR, then vi;
// the opener the config file's, then the system's. Each is given the
// paths at the end when it has no {paths}, and only one that has {line}
// is given a line.
func TestEditorAndOpener(t *testing.T) {
	env := func(vars ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(vars); i += 2 {
				if vars[i] == k {
					return vars[i+1]
				}
			}
			return ""
		}
	}
	for _, tt := range []struct {
		name string
		set  []string
		env  func(string) string
		want string
	}{
		{"the config file's", []string{"nvim", "+{line}", "{paths}", "-c", "set nu"}, env("VISUAL", "code", "EDITOR", "vim"), "nvim,+{line},{paths},-c,set nu"},
		{"the config file's, the paths at the end", []string{"hx"}, env("VISUAL", "code"), "hx,{paths}"},
		{"$VISUAL over $EDITOR", nil, env("VISUAL", "code  -w", "EDITOR", "vim"), "code,-w,{paths}"},
		{"$EDITOR", nil, env("VISUAL", " ", "EDITOR", "nvim -u NONE"), "nvim,-u,NONE,{paths}"},
		{"vi", nil, env(), "vi,{paths}"},
	} {
		if got := editor(tt.set, tt.env); strings.Join(got, ",") != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
	if got := opener([]string{"open", "-a", "Preview"}, "darwin"); strings.Join(got, ",") != "open,-a,Preview,{paths}" {
		t.Errorf("opener of the config file: %q", got)
	}
	// One that takes {path} is given the path there alone.
	if got := opener([]string{"open", "-R", "{path}"}, "darwin"); strings.Join(got, ",") != "open,-R,{path}" {
		t.Errorf("opener with {path}: %q", got)
	}
	if got := editor([]string{"vim", "--", "x{path}"}, env()); strings.Join(got, ",") != "vim,--,x{path}" {
		t.Errorf("editor with {path}: %q", got)
	}
	if got := opener([]string{"xdg-open", "{paths}"}, "windows"); strings.Join(got, ",") != "xdg-open,{paths}" {
		t.Errorf("opener of the config file on a system with none: %q", got)
	}
	if strings.Join(opener(nil, "darwin"), ",") != "open,{paths}" || strings.Join(opener(nil, "linux"), ",") != "xdg-open,{paths}" || opener(nil, "windows") != nil {
		t.Error("the system's opener")
	}
	// What the screen runs from a pane: line 1 where {line} is, and no
	// line for an editor without it.
	for _, tt := range []struct {
		argv []string
		want string
	}{
		{editor([]string{"nvim", "+{line}"}, env()), "nvim,+{line},{paths}"},
		{editor(nil, env("EDITOR", "vim")), "vim,{paths}"},
	} {
		got, err := command.Expand(tt.argv, command.Vars{Paths: []string{"/a/x", "/a/y"}, Line: 1})
		want := strings.ReplaceAll(strings.ReplaceAll(tt.want, "{line}", "1"), "{paths}", "/a/x,/a/y")
		if err != nil || strings.Join(got, ",") != want {
			t.Errorf("%q: %q, %v, want %q", tt.argv, got, err, want)
		}
	}
}

// Every setting of the config file that the screen takes reaches it.
func TestScreenSettings(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "dict"), []byte("かな\t仮名\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse("config.toml", []byte(`
[theme]
dark = "latte"
light = "default"
[trash]
command = ["gomi", "{paths}"]
[preview]
position = "split"
[tabs]
show_numbers = false
new_dir = "home"
[search]
migemo_dict = "~/dict"
[pane]
show_hidden = true
sort = "size"
sort_reverse = true
dirs_first = false
[programs]
open = ["open", "-R"]
[log]
rows = 0
[[actions]]
key = "z"
name = "zip"
run = ["zip", "{paths}"]
confirm = true
`))
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"EDITOR": "nvim -u NONE", "TERM_PROGRAM": "WezTerm"}
	s := screenSettings(cfg, "/start", home, func(k string) string { return env[k] })
	switch {
	case s.ThemeDark != "latte" || s.ThemeLight != "default":
		t.Errorf("theme %q %q", s.ThemeDark, s.ThemeLight)
	case strings.Join(s.Trash, " ") != "gomi {paths}":
		t.Errorf("trash %v", s.Trash)
	case !s.PreviewSplit:
		t.Error("the preview is not split")
	case s.TabNumbers || s.NewTabDir != "home":
		t.Errorf("tabs: numbers %v, new %q", s.TabNumbers, s.NewTabDir)
	case len(s.Actions) != 1 || s.Actions[0].Key != "z" || !s.Actions[0].Confirm:
		t.Errorf("actions %+v", s.Actions)
	case strings.Join(s.Editor, " ") != "nvim -u NONE {paths}":
		t.Errorf("editor %v", s.Editor)
	case strings.Join(s.Open, " ") != "open -R {paths}":
		t.Errorf("open %v", s.Open)
	case s.Sort != (tui.Sort{By: "size", Reverse: true}) || !s.ShowHidden:
		t.Errorf("pane: sort %+v, hidden shown %v", s.Sort, s.ShowHidden)
	case s.LogRows != 0:
		t.Errorf("log rows %d", s.LogRows)
	case !s.NoPlaceholders:
		t.Error("WezTerm draws placeholders")
	case s.Dir != "/start" || s.Home != home:
		t.Errorf("dir %q, home %q", s.Dir, s.Home)
	case s.Migemo == nil:
		t.Fatal("no migemo dictionary")
	}
	if _, err := s.Migemo(); err != nil {
		t.Errorf("the dictionary at ~/dict: %v", err)
	}

	// The defaults: no dictionary, numbers on, a new tab where the shown
	// one is.
	s = screenSettings(config.Default(), "/start", home, func(string) string { return "" })
	if s.Migemo != nil || !s.TabNumbers || s.NewTabDir != "current" || s.PreviewSplit || s.NoPlaceholders {
		t.Errorf("defaults: %+v", s)
	}
	// The config file's defaults are the screen's own, which the frame of
	// a pane compares a tab with, and its orders are the screen's.
	if s.Sort != tui.DefaultSort || s.ShowHidden || s.LogRows != tui.LogRowsShare {
		t.Errorf("defaults: sort %+v, hidden shown %v, log rows %d", s.Sort, s.ShowHidden, s.LogRows)
	}
	if !slices.Equal(config.SortOrders, tui.SortOrders) {
		t.Errorf("the orders: config %q, screen %q", config.SortOrders, tui.SortOrders)
	}
}

// tfx makes the fd command: the user's options first, then tfx's own,
// --hidden where the hidden files are shown, and the directory last.
func TestFdCommand(t *testing.T) {
	got := fdCommand([]string{"--no-ignore"}, "/a b", true)
	want := []string{"fd", "--no-ignore", "--color", "never", "--print0", "--type", "f", "--type", "d", "--hidden", ".", "/a b"}
	if !slices.Equal(got, want) {
		t.Errorf("hidden shown: %q", got)
	}
	if got := fdCommand(nil, "/a", false); slices.Contains(got, "--hidden") || got[len(got)-1] != "/a" {
		t.Errorf("hidden not shown: %q", got)
	}
}

// fd as tfx runs it prints what the engine reads: each path under the
// directory, ended by a NUL, a directory's with a slash. Skipped where fd
// is not installed.
func TestFdOutput(t *testing.T) {
	if !command.Found(fdProgram) {
		t.Skip("fd is not installed")
	}
	dir := t.TempDir()
	for _, d := range []string{"sub/deeper", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "a b.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []bool{false, true} {
		var got []string
		err := command.Stream(t.Context(), fdCommand(nil, dir, hidden), 0, func(items []string) { got = append(got, items...) })
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		want := []string{dir + "/sub/", dir + "/sub/a b.txt", dir + "/sub/deeper/"}
		if hidden {
			want = append([]string{dir + "/.hidden/"}, want...)
		}
		if !slices.Equal(got, want) {
			t.Errorf("hidden %v: %q, want %q", hidden, got, want)
		}
	}
}

// Quick Look is there on macOS alone.
func TestQuickLookOnlyOnDarwin(t *testing.T) {
	if quickLook("darwin") == nil {
		t.Error("none on darwin")
	}
	for _, goos := range []string{"linux", "freebsd", "windows"} {
		if quickLook(goos) != nil {
			t.Errorf("one on %s", goos)
		}
	}
}
