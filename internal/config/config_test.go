package config

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A file that is not there, and the file written on the first run, leave
// every setting at its default.
func TestLoadDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tfx", "config.toml")
	cfg, err := Load(path)
	if err != nil || !reflect.DeepEqual(cfg, Default()) {
		t.Fatalf("Load of no file = %+v, %v", cfg, err)
	}
	if err := WriteTemplate(path); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil || !reflect.DeepEqual(cfg, Default()) {
		t.Fatalf("Load of the template = %+v, %v", cfg, err)
	}
	// A second run leaves the file alone.
	if err := os.WriteFile(path, []byte("[log]\nlevel = \"debug\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteTemplate(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "debug") {
		t.Errorf("WriteTemplate replaced the file: %q", b)
	}
}

func TestParse(t *testing.T) {
	src := `
[preview]
position = "split"

[trash]
command = ["trash-put", "--", "{paths}"]

[rename]
bulk_command = ["naminator", "{paths}"]

[search]
migemo_dict = "~/dict/migemo-dict"

[theme]
dark = "latte"

[pane]
show_hidden = true
sort = "modified"
sort_reverse = true
dirs_first = false
view = "tree"

[programs]
editor = ["nvim", "+{line}"]
open = ["open", "-a", "Preview", "{paths}"]

[finder]
args = ["--no-ignore", "--follow", "--exclude=node_modules"]

[log]
rows = 0

[viewer]
line_numbers = true

[keys]
copy = "C"
move = ["M", "ctrl+m"]
delete = []
`
	cfg, err := Parse("config.toml", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Preview.Position != "split" || !slices.Equal(cfg.Trash.Command, []string{"trash-put", "--", "{paths}"}) ||
		cfg.Search.MigemoDict != "~/dict/migemo-dict" || cfg.Theme.Dark != "latte" || cfg.Theme.Light != "latte" || cfg.Log.Level != "info" {
		t.Errorf("cfg = %+v", cfg)
	}
	if !slices.Equal(cfg.Rename.BulkCommand, []string{"naminator", "{paths}"}) || len(Default().Rename.BulkCommand) != 0 {
		t.Errorf("rename %+v", cfg.Rename)
	}
	if cfg.Pane != (Pane{ShowHidden: true, Sort: "modified", SortReverse: true, View: "tree"}) || cfg.Log.Rows == nil || *cfg.Log.Rows != 0 ||
		!slices.Equal(cfg.Programs.Editor, []string{"nvim", "+{line}"}) || !slices.Equal(cfg.Programs.Open, []string{"open", "-a", "Preview", "{paths}"}) {
		t.Errorf("pane %+v, programs %+v, log %+v", cfg.Pane, cfg.Programs, cfg.Log)
	}
	if !slices.Equal(cfg.Finder.Args, []string{"--no-ignore", "--follow", "--exclude=node_modules"}) || len(Default().Finder.Args) != 0 {
		t.Errorf("finder %+v", cfg.Finder)
	}
	if !cfg.Viewer.LineNumbers || Default().Viewer.LineNumbers {
		t.Errorf("viewer %+v, default %+v", cfg.Viewer, Default().Viewer)
	}
	want := map[string][]string{"copy": {"C"}, "move": {"M", "ctrl+m"}, "delete": {}}
	for name, keys := range want {
		if got := cfg.Keys[name]; got.Err != nil || !slices.Equal(got.Keys, keys) {
			t.Errorf("keys.%s = %+v, want %q", name, got, keys)
		}
	}
}

// Every mistake is shown where it is in the file: file:line:col, what is
// wrong, and the line with the mistake marked.
func TestMistakes(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "a key that is not a setting",
			src:  "[preview]\npositon = \"split\"\n",
			want: `config.toml:2:1: "preview.positon" is not a setting; did you mean "preview.position"?
  |
2 | positon = "split"
  | ^~~~~~~`,
		},
		{
			name: "a table that is not one",
			src:  "[trahs]\ncommand = []\n",
			want: `config.toml:1:2: "trahs" is not a setting; did you mean "trash"?`,
		},
		{
			name: "a value not among the choices",
			src:  "[preview]\nposition = \"spilt\"\n",
			want: `config.toml:2:12: preview.position is one of "other", "split", not "spilt"; did you mean "split"?
  |
2 | position = "spilt"
  |            ^~~~~~~`,
		},
		{
			name: "a tab setting that is not true or false",
			src:  "[tabs]\nshow_numbers = \"yes\"\n",
			want: `config.toml:2:16: tabs.show_numbers must be true or false, got string`,
		},
		{
			name: "a new tab's directory not among the choices",
			src:  "[tabs]\nnew_dir = \"cur\"\n",
			want: `config.toml:2:11: tabs.new_dir is one of "current", "home", "start", not "cur"`,
		},
		{
			name: "a value of the wrong type",
			src:  "[trash]\ncommand = \"gomi\"\n",
			want: `config.toml:2:11: trash.command must be a list, got string`,
		},
		{
			name: "a command with no paths",
			src:  "[trash]\ncommand = [\"gomi\"]\n",
			want: `config.toml:2:1: trash.command has no {paths}, so no file would be given to the command`,
		},
		{
			name: "paths in place of the command",
			src:  "[trash]\ncommand = [\"{paths}\", \"gomi\"]\n",
			want: `config.toml:2:12: trash.command: the command comes first, before {paths}`,
		},
		{
			name: "a bulk rename with no paths",
			src:  "[rename]\nbulk_command = [\"naminator\"]\n",
			want: `config.toml:2:1: rename.bulk_command has no {paths}, so no file would be given to the command`,
		},
		{
			name: "paths in place of the bulk rename program",
			src:  "[rename]\nbulk_command = [\"{paths}\", \"naminator\"]\n",
			want: `config.toml:2:17: rename.bulk_command: the command comes first, before {paths}`,
		},
		{
			name: "paths inside an argument of the bulk rename",
			src:  "[rename]\nbulk_command = [\"vidir\", \"--files={paths}\"]\n",
			want: `rename.bulk_command: {paths} must be an argument on its own, as it becomes one argument for each path`,
		},
		{
			name: "an order that is not one",
			src:  "[pane]\nsort = \"date\"\n",
			want: `config.toml:2:8: pane.sort is one of "name", "modified", "size", "extension", not "date"`,
		},
		{
			name: "a view that is not one",
			src:  "[pane]\nview = \"tree-ish\"\n",
			want: `config.toml:2:8: pane.view is one of "list", "tree", not "tree-ish"`,
		},
		{
			name: "hidden files that are not true or false",
			src:  "[pane]\nshow_hidden = 1\n",
			want: `config.toml:2:15: pane.show_hidden must be true or false, got integer`,
		},
		{
			name: "a placeholder as the editor",
			src:  "[programs]\neditor = [\"{paths}\"]\n",
			want: `config.toml:2:11: programs.editor: the program comes first, before the placeholders`,
		},
		{
			name: "a line as the opener",
			src:  "[programs]\nopen = [\"x{line}\", \"{paths}\"]\n",
			want: `programs.open: the program comes first, before the placeholders`,
		},
		{
			name: "an empty program",
			src:  "[programs]\neditor = [\"\", \"{paths}\"]\n",
			want: `config.toml:2:11: programs.editor: the program is empty`,
		},
		{
			name: "paths inside an argument of the editor",
			src:  "[programs]\neditor = [\"vim\", \"--file={paths}\"]\n",
			want: `config.toml:2:18: programs.editor: {paths} must be an argument on its own, as it becomes one argument for each path`,
		},
		{
			name: "a word alone in the finder's arguments",
			src:  "[finder]\nargs = [\"--exclude\", \"node_modules\"]\n",
			want: `config.toml:2:9: finder.args: --exclude takes its value after =, as --exclude=value`,
		},
		{
			name: "an option that changes what fd prints",
			src:  "[finder]\nargs = [\"--no-ignore\", \"--exec=rm\"]\n",
			want: `config.toml:2:24: finder.args: "--exec=rm" is not an option tfx gives fd`,
		},
		{
			name: "short options that carry one that runs a command",
			src:  "[finder]\nargs = [\"-Hxrm\"]\n",
			want: `finder.args: "-Hxrm" is not an option tfx gives fd`,
		},
		{
			name: "a capital short option that runs a command",
			src:  "[finder]\nargs = [\"-HXrm\"]\n",
			want: `finder.args: "-HXrm" is not an option tfx gives fd`,
		},
		{
			name: "an alias of --quiet",
			src:  "[finder]\nargs = [\"--has-results\"]\n",
			want: `finder.args: "--has-results" is not an option tfx gives fd`,
		},
		{
			name: "an option that takes the next argument as a pattern",
			src:  "[finder]\nargs = [\"--and\"]\n",
			want: `finder.args: "--and" is not an option tfx gives fd`,
		},
		{
			name: "the hidden files, which follow the tab",
			src:  "[finder]\nargs = [\"--unrestricted\"]\n",
			want: `finder.args: "--unrestricted" is not an option tfx gives fd`,
		},
		{
			name: "a value given to a flag",
			src:  "[finder]\nargs = [\"--follow=yes\"]\n",
			want: `finder.args: --follow takes no value`,
		},
		{
			name: "the end of the options in the finder's arguments",
			src:  "[finder]\nargs = [\"--\"]\n",
			want: `finder.args: "--" is not an option tfx gives fd`,
		},
		{
			name: "too many log rows",
			src:  "[log]\nrows = 11\n",
			want: `config.toml:2:8: log.rows is from 0 to 10, not 11`,
		},
		{
			name: "fewer than no log rows",
			src:  "[log]\nrows = -1\n",
			want: `log.rows is from 0 to 10, not -1`,
		},
		{
			name: "log rows that are not a number",
			src:  "[log]\nrows = \"4\"\n",
			want: `config.toml:2:8: log.rows must be a number, got string`,
		},
		{
			name: "a theme that does not exist",
			src:  "[theme]\nlight = \"late\"\n",
			want: `did you mean "latte"?`,
		},
		{
			name: "an empty path",
			src:  "[search]\nmigemo_dict = \"\"\n",
			want: `config.toml:2:15: search.migemo_dict must be a path, or "off"`,
		},
		{
			name: "a table written as a value",
			src:  "keys = \"a\"\n",
			want: `config.toml:1:8: keys must be a table, got string`,
		},
		{
			name: "a file that does not parse",
			src:  "[preview\n",
			want: "config.toml:1:",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tt.src), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatal("no mistake reported")
			}
			got := strings.ReplaceAll(err.Error(), path, "config.toml")
			if !strings.Contains(got, tt.want) {
				t.Errorf("got\n%s\nwant it to contain\n%s", got, tt.want)
			}
			var ps Problems
			if !errors.As(err, &ps) || len(ps) == 0 {
				t.Errorf("the error does not unwrap to Problems: %#v", err)
			}
		})
	}
}

// A [keys] value that is neither a key nor a list of keys is kept as a
// mistake for the keymap to report with the others.
func TestKeysOfTheWrongType(t *testing.T) {
	cfg, err := Parse("config.toml", []byte("[keys]\ncopy = 1\nmove = [\"m\", 2]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Keys["copy"].Err == nil || cfg.Keys["move"].Err == nil {
		t.Errorf("keys = %+v", cfg.Keys)
	}
}

// The table of settings and the decoded doc have the same keys, so every
// setting written is read and checked, and every key read is in the table.
func TestSettingsMatchDoc(t *testing.T) {
	var fromDoc []string
	for _, table := range settingsIn(nil) {
		if table == "keys" {
			continue
		}
		for _, key := range settingsIn([]string{table}) {
			fromDoc = append(fromDoc, table+"."+key)
		}
	}
	var fromTable []string
	for _, s := range settings {
		fromTable = append(fromTable, s.Key)
		if name, _ := splitKey(s.Key); !slices.ContainsFunc(tables, func(tb table) bool { return tb.Name == name }) {
			t.Errorf("%s is in no table of the reference", s.Key)
		}
	}
	slices.Sort(fromDoc)
	slices.Sort(fromTable)
	if !slices.Equal(fromDoc, fromTable) {
		t.Errorf("doc has %q, the table %q", fromDoc, fromTable)
	}
	if ps := checkSettings(Default()); len(ps) > 0 {
		t.Errorf("the defaults have mistakes: %v", ps)
	}
}

// Every setting the manual shows, uncommented, is read back at its
// default, so what tfx config reference prints can be copied as it is.
func TestManualParses(t *testing.T) {
	setting, header := regexp.MustCompile(`^[a-z_]+ = `), regexp.MustCompile(`^\[[a-z_]+\]$`)
	// A setting shown by an example has no default to read back.
	examples := map[string]bool{}
	for _, s := range settings {
		if s.Example != "" {
			examples[s.Key] = true
		}
	}
	var b strings.Builder
	example := false // the [[actions]] example sets no default
	table := ""
	for line := range strings.SplitSeq(Manual(""), "\n") {
		l, ok := strings.CutPrefix(line, "# ")
		switch {
		case l == "[[actions]]":
			example = true
		case header.MatchString(l):
			example = false
			table = strings.Trim(l, "[]")
		}
		if !ok || example {
			continue
		}
		key, _, _ := strings.Cut(l, " = ")
		if header.MatchString(l) || setting.MatchString(l) && !examples[table+"."+key] {
			b.WriteString(l + "\n")
		}
	}
	cfg, err := Parse("manual", []byte(b.String()))
	if err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Errorf("the manual's values are not the defaults: %+v", cfg)
	}
}

func TestActions(t *testing.T) {
	cfg, err := Parse("c.toml", []byte(`
[[actions]]
key = "z"
name = "zip"
run = ["zip", "-r", "a.zip", "{paths}"]
confirm = true

[[actions]]
name = "edit in vim"
run = ["vim", "--", "{path}"]
interactive = true
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Actions) != 2 || cfg.Actions[0].Key != "z" || !cfg.Actions[0].Confirm || !cfg.Actions[1].Interactive {
		t.Errorf("actions %+v", cfg.Actions)
	}
	for _, tt := range []struct{ src, want string }{
		{"[[actions]]\nrun = [\"ls\"]\n", "c.toml:1:3: an action needs a name"},
		{"[[actions]]\nname = \"a\"\n", "needs run"},
		{"[[actions]]\nname = \"a\"\nrun = [\"ls\"]\n[[actions]]\nname = \"a\"\nrun = [\"ls\"]\n", "c.toml:5:8: actions: \"a\" is the name of an earlier action"},
		{"[[actions]]\nname = \"a\"\nrun = [\"ls\", \"--x={paths}\"]\n", "must be an argument on its own"},
		{"[[actions]]\nname = \"a\"\nrun = [\"{path}\"]\n", "the program comes first"},
	} {
		path := filepath.Join(t.TempDir(), "c.toml")
		if err := os.WriteFile(path, []byte(tt.src), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := Load(path)
		if err == nil || !strings.Contains(strings.ReplaceAll(err.Error(), path, "c.toml"), tt.want) {
			t.Errorf("%q: %v, want %q", tt.src, err, tt.want)
		}
	}
}

// Every option [finder] args takes is one the installed fd knows, and
// lists entries as tfx reads them. Skipped where fd is not installed.
func TestFinderArgsFdKnows(t *testing.T) {
	if _, err := exec.LookPath("fd"); err != nil {
		t.Skip("fd is not installed")
	}
	values := map[string]string{
		"--exclude": "x", "--max-depth": "1", "--min-depth": "1", "--exact-depth": "1", "--ignore-file": "/dev/null",
		"--ignore-contain": "x", "--size": "-1k", "--changed-within": "1d", "--changed-before": "1d",
		"--extension": "txt", "--owner": "root",
	}
	args := slices.Clone(fdFlags)
	for _, o := range fdValueOptions {
		v, ok := values[o]
		if !ok {
			t.Fatalf("no value to try %s with", o)
		}
		args = append(args, o+"="+v)
	}
	if ps := (fdArgsKind{}).check("finder.args", args); len(ps) > 0 {
		t.Fatal(ps)
	}
	dir := t.TempDir()
	for _, a := range args {
		cmd := exec.Command("fd", a, "--color", "never", "--print0", "--type", "f", "--type", "d", ".", dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("fd %s: %v: %s", a, err, out)
		}
	}
}
