// Package config reads tfx's config file, $XDG_CONFIG_HOME/tfx/config.toml,
// and reports every mistake in it where it is, as file:line:col with the
// line marked, rather than starting with a setting tfx did not read.
//
// The file follows one shape: a table for each part of tfx, snake_case
// names, "off" to turn a thing off, and never 0 or "" for "the default".
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/babarot/tfx/internal/near"
	"github.com/babarot/tfx/internal/theme"
)

// File is the config file, every setting at its default where the file
// leaves it out.
type File struct {
	Preview  Preview  `toml:"preview"`
	Pane     Pane     `toml:"pane"`
	Tabs     Tabs     `toml:"tabs"`
	Trash    Trash    `toml:"trash"`
	Rename   Rename   `toml:"rename"`
	Programs Programs `toml:"programs"`
	Search   Search   `toml:"search"`
	Finder   Finder   `toml:"finder"`
	Theme    Theme    `toml:"theme"`
	Log      Log      `toml:"log"`
	Viewer   Viewer   `toml:"viewer"`
	// Actions are the commands of [[actions]], in the order of the file.
	Actions []Action `toml:"actions"`
	// Keys are the keys set for each action, by its name; the keymap
	// checks them.
	Keys map[string]KeyList `toml:"-"`
}

type Preview struct {
	// Position is "other" (in place of the other pane) or "split" (below
	// both panes).
	Position string `toml:"position"`
}

// Pane is how a pane lists a directory, as each new tab starts: a tab
// changes its own with keys.
type Pane struct {
	// ShowHidden shows the names that start with a dot.
	ShowHidden bool `toml:"show_hidden"`
	// Sort is what the rows are ordered by: one of SortOrders.
	Sort string `toml:"sort"`
	// SortReverse turns the order around.
	SortReverse bool `toml:"sort_reverse"`
	// DirsFirst lists the directories before the files.
	DirsFirst bool `toml:"dirs_first"`
	// View is how a tab shows its directory: one of Views.
	View string `toml:"view"`
}

// Views are the values of [pane] view.
var Views = []string{"list", "tree"}

// SortOrders are the values of [pane] sort.
var SortOrders = []string{"name", "modified", "size", "extension"}

type Tabs struct {
	// ShowNumbers puts each tab's number before its name.
	ShowNumbers bool `toml:"show_numbers"`
	// NewDir is the directory a new tab opens: "current" (the tab shown),
	// "home" or "start" (where tfx started).
	NewDir string `toml:"new_dir"`
}

type Trash struct {
	// Command is the command and its arguments; none when empty.
	Command []string `toml:"command"`
}

type Rename struct {
	// BulkCommand is the command that renames the marked files and its
	// arguments; none when empty.
	BulkCommand []string `toml:"bulk_command"`
}

// Programs are the programs that open files: the editor and the default
// app. Each is a command and its arguments; empty for tfx's own choice.
type Programs struct {
	// Editor is the editor; $VISUAL, $EDITOR or vi when empty.
	Editor []string `toml:"editor"`
	// Open opens a file with its app; the system's way when empty.
	Open []string `toml:"open"`
}

type Search struct {
	// MigemoDict is the path of a migemo dictionary, or Off.
	MigemoDict string `toml:"migemo_dict"`
}

// Finder is the finder, which lists what is under a directory with fd.
type Finder struct {
	// Args are added to the fd command tfx makes.
	Args []string `toml:"args"`
}

// Action is a command of [[actions]]: a program run on the files of the
// active pane, with no shell.
type Action struct {
	// Key runs it from a pane; none when empty, and the palette runs it
	// by Name.
	Key string `toml:"key"`
	// Name is what the palette and the messages call it.
	Name string `toml:"name"`
	// Run is the program and its arguments, in which the placeholders are
	// replaced (see Placeholders).
	Run []string `toml:"run"`
	// Interactive gives it the terminal until it ends, as an editor needs.
	Interactive bool `toml:"interactive"`
	// Confirm asks before it runs.
	Confirm bool `toml:"confirm"`
}

type Theme struct {
	Dark  string `toml:"dark"`
	Light string `toml:"light"`
}

// Viewer is the full-screen viewer of a file.
type Viewer struct {
	// LineNumbers starts the viewer with its line numbers shown.
	LineNumbers bool `toml:"line_numbers"`
}

type Log struct {
	Level string `toml:"level"`
	// Rows is how many records the log area shows; 0 hides it. Unset,
	// the log area takes a share of the screen's height.
	Rows *int `toml:"rows"`
}

// MaxLogRows is the most rows [log] rows takes: more would leave the panes
// too few on a terminal of an ordinary height.
const MaxLogRows = 10

// KeyList is the keys set for an action: a key or a list of keys in the
// file. Err says why the value is not one.
type KeyList struct {
	Keys []string
	Err  error
}

// doc is the file as it is decoded: File with [keys] left as written, for
// the keymap to read.
type doc struct {
	Preview  Preview        `toml:"preview"`
	Pane     Pane           `toml:"pane"`
	Tabs     Tabs           `toml:"tabs"`
	Trash    Trash          `toml:"trash"`
	Rename   Rename         `toml:"rename"`
	Programs Programs       `toml:"programs"`
	Search   Search         `toml:"search"`
	Finder   Finder         `toml:"finder"`
	Theme    Theme          `toml:"theme"`
	Log      Log            `toml:"log"`
	Viewer   Viewer         `toml:"viewer"`
	Actions  []Action       `toml:"actions"`
	Keys     map[string]any `toml:"keys"`
}

// Default is every setting at its default.
func Default() File {
	return File{
		Preview: Preview{Position: "other"},
		Pane:    Pane{Sort: "name", DirsFirst: true, View: "list"},
		Tabs:    Tabs{ShowNumbers: true, NewDir: "current"},
		Search:  Search{MigemoDict: Off},
		Finder:  Finder{Args: []string{}},
		Theme:   Theme{Dark: theme.DefaultDark, Light: theme.DefaultLight},
		Log:     Log{Level: "info"},
	}
}

// Path is where the config file is: $XDG_CONFIG_HOME/tfx/config.toml, or
// ~/.config/tfx/config.toml.
func Path() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(homeDir(), ".config")
	}
	return filepath.Join(dir, "tfx", "config.toml")
}

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return "."
}

// Template is what tfx writes as the config file on the first run: no
// setting, only where to find them, so that every setting follows its
// default until it is written.
const Template = `# tfx settings. Only what you change goes here: a setting left out takes
# its default, and follows it when a later version changes it.
# tfx config reference prints every setting with what it does.
`

// WriteTemplate writes Template at path, unless a file is there.
func WriteTemplate(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := f.WriteString(Template); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Load reads the config file at path: the defaults when there is none. The
// error, when the file has mistakes, shows them in the file (see Report),
// and unwraps to Problems.
func Load(path string) (File, error) {
	src, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return File{}, fmt.Errorf("read %s: %w", path, err)
	}
	return Parse(path, src)
}

// Parse reads src, the config file at path, as Load does. path only names
// the file in the mistakes reported.
func Parse(path string, src []byte) (File, error) {
	cfg := Default()
	d := doc{Preview: cfg.Preview, Pane: cfg.Pane, Tabs: cfg.Tabs, Trash: cfg.Trash, Rename: cfg.Rename, Programs: cfg.Programs, Search: cfg.Search, Finder: cfg.Finder, Theme: cfg.Theme, Log: cfg.Log, Viewer: cfg.Viewer}
	if err := toml.NewDecoder(bytes.NewReader(src)).DisallowUnknownFields().Decode(&d); err != nil {
		return File{}, Report(path, decodeProblems(err))
	}
	cfg.Preview, cfg.Pane, cfg.Tabs, cfg.Trash, cfg.Rename, cfg.Programs = d.Preview, d.Pane, d.Tabs, d.Trash, d.Rename, d.Programs
	cfg.Search, cfg.Finder, cfg.Theme, cfg.Log, cfg.Viewer = d.Search, d.Finder, d.Theme, d.Log, d.Viewer
	cfg.Actions = d.Actions
	cfg.Keys = keysFrom(d.Keys)
	if ps := append(checkSettings(cfg), checkActions(cfg.Actions)...); len(ps) > 0 {
		return File{}, Report(path, ps)
	}
	return cfg, nil
}

// keysFrom reads [keys] as written: each a string or a list of strings.
func keysFrom(t map[string]any) map[string]KeyList {
	if len(t) == 0 {
		return nil
	}
	k := map[string]KeyList{}
	for name, v := range t {
		k[name] = keyListFrom(v)
	}
	return k
}

func keyListFrom(v any) KeyList {
	bad := KeyList{Err: errors.New("must be a key or a list of keys, as strings")}
	switch v := v.(type) {
	case string:
		return KeyList{Keys: []string{v}}
	case []any:
		keys := []string{}
		for _, e := range v {
			s, ok := e.(string)
			if !ok {
				return bad
			}
			keys = append(keys, s)
		}
		return KeyList{Keys: keys}
	}
	return bad
}

// decodeProblems are the mistakes the decoder found: keys that are not
// settings, with the closest when there is one, and values of the wrong
// type.
func decodeProblems(err error) Problems {
	if strict, ok := errors.AsType[*toml.StrictMissingError](err); ok {
		var ps Problems
		for _, e := range strict.Errors {
			key := []string(e.Key())
			name := strings.Join(key, ".")
			msg := fmt.Sprintf("%q is not a setting", name)
			if c, ok := near.Closest(key[len(key)-1], settingsIn(key[:len(key)-1])); ok {
				msg += fmt.Sprintf("; did you mean %q?", strings.Join(append(slices.Clone(key[:len(key)-1]), c), "."))
			}
			ps = append(ps, Problem{Key: key, Index: -1, AtKey: true, Message: msg})
		}
		return ps
	}
	if de, ok := errors.AsType[*toml.DecodeError](err); ok {
		msg := strings.TrimPrefix(de.Error(), "toml: ")
		if m := wrongType.FindStringSubmatch(msg); m != nil && len(de.Key()) > 0 {
			setting := strings.Join(de.Key(), ".")
			return Problems{problem(setting, "%s must be %s, got %s", setting, goTypeWords(m[2]), m[1])}
		}
		line, col := de.Position()
		return Problems{{Line: line, Col: col, Index: -1, Message: msg}}
	}
	return Problems{{Index: -1, Message: err.Error()}}
}

var wrongType = regexp.MustCompile(`^cannot decode TOML (\w+) into struct field \S+ of type (.+)$`)

// goTypeWords is a Go type as the file's values are called.
func goTypeWords(t string) string {
	t = strings.TrimPrefix(t, "*")
	switch {
	case t == "bool":
		return "true or false"
	case t == "string":
		return "a string"
	case strings.HasPrefix(t, "int"), strings.HasPrefix(t, "uint"), strings.HasPrefix(t, "float"):
		return "a number"
	case strings.HasPrefix(t, "[]"):
		return "a list"
	case strings.HasPrefix(t, "map["):
		return "a table"
	}
	return t
}

// settingsIn are the keys the file may have in table, a path of table
// names from the top ([] for the top), read from the toml tags of doc.
func settingsIn(table []string) []string {
	t := reflect.TypeFor[doc]()
	for _, name := range table {
		f, ok := fieldTagged(t, name)
		if !ok {
			return nil
		}
		t = f.Type
		if t.Kind() != reflect.Struct {
			return nil
		}
	}
	return tagsOf(t)
}

func fieldTagged(t reflect.Type, name string) (reflect.StructField, bool) {
	for f := range t.Fields() {
		if tag, _, _ := strings.Cut(f.Tag.Get("toml"), ","); tag == name {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

// tagsOf are the toml names of t's fields.
func tagsOf(t reflect.Type) []string {
	var names []string
	for f := range t.Fields() {
		if tag, _, _ := strings.Cut(f.Tag.Get("toml"), ","); tag != "" && tag != "-" {
			names = append(names, tag)
		}
	}
	return names
}
