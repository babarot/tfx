package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/babarot/tfx/internal/near"
	"github.com/babarot/tfx/internal/theme"
)

// The settings are defined once, here: the checks of each value, the text
// tfx config reference prints and the reference page are made from this
// table. The file is decoded into the doc struct, and a test keeps the
// table and doc's toml tags one to one.
//
// A setting is made only of what people want differently. What has one
// right answer (how often a network volume is polled, how many reads run
// at once, how wide a popup is) is a constant, not a setting.

// setting is one key of a table.
type setting struct {
	// Key is table.key.
	Key string
	// Doc says what the setting does, above it in the reference.
	Doc  string
	Kind kind
	// Value is the setting in f.
	Value func(f File) any
	// Example is shown in place of the default, when the default is not a
	// value worth writing (none at all).
	Example string
}

// table is a table of the file, in the order the reference shows them.
type table struct {
	Name string
	Doc  string
}

// kind is what values a setting takes.
type kind interface {
	// check reports what is wrong with v, the setting's value, at key.
	check(key string, v any) Problems
	// toml is v as the file writes it.
	toml(v any) string
	// words is what values the kind takes, in words.
	words() string
}

type (
	// enumKind is one of Values.
	enumKind struct{ Values []string }
	// boolKind is true or false. The file's decoder refuses any other
	// value, with where it is.
	boolKind struct{}
	// offPathKind is a path to a file, or "off".
	offPathKind struct{}
	// commandKind is a command and its arguments, as a list of strings, in
	// which "{paths}" becomes the paths acted on, one argument each. An
	// empty list is no command.
	commandKind struct{}
	// programKind is a program that opens files and its arguments, as a
	// list of strings, which may hold the placeholders: the paths go at
	// the end when it has neither "{paths}" nor "{path}". An empty list is
	// tfx's own choice.
	programKind struct{}
	// rangeKind is a whole number from Min to Max.
	rangeKind struct{ Min, Max int }
	// fdArgsKind is arguments added to the fd command tfx makes, as a list
	// of strings: only the long options of fdFlags, and those of
	// fdValueOptions with their value after =.
	fdArgsKind struct{}
)

func (k enumKind) check(key string, v any) Problems { return oneOf(key, as[string](v), k.Values) }
func (boolKind) check(_ string, v any) Problems     { _ = as[bool](v); return nil }
func (boolKind) toml(v any) string                  { return fmt.Sprintf("%t", v) }
func (boolKind) words() string                      { return "`true` or `false`" }
func (enumKind) toml(v any) string                  { return fmt.Sprintf("%q", v) }
func (k enumKind) words() string                    { return "one of " + codeList(k.Values) }

func (offPathKind) check(key string, v any) Problems {
	if strings.TrimSpace(as[string](v)) == "" {
		return Problems{problem(key, `%s must be a path, or "off"`, key)}
	}
	return nil
}
func (offPathKind) toml(v any) string { return fmt.Sprintf("%q", v) }
func (offPathKind) words() string     { return "path, or `\"off\"`" }

func (commandKind) check(key string, v any) Problems {
	argv := as[[]string](v)
	if len(argv) == 0 {
		return nil
	}
	var ps Problems
	if strings.TrimSpace(argv[0]) == "" {
		ps = append(ps, Problem{Key: strings.Split(key, "."), Index: 0, Message: key + ": the command is empty"})
	}
	if argv[0] == Paths {
		ps = append(ps, Problem{Key: strings.Split(key, "."), Index: 0, Message: key + ": the command comes first, before " + Paths})
	}
	for i, arg := range argv {
		if arg != Paths && strings.Contains(arg, Paths) {
			ps = append(ps, Problem{Key: strings.Split(key, "."), Index: i, Message: key + ": " + Paths + " must be an argument on its own, as it becomes one argument for each path"})
		}
	}
	if !slices.Contains(argv, Paths) {
		ps = append(ps, problem(key, "%s has no %s, so no file would be given to the command", key, Paths))
	}
	return ps
}
func (commandKind) toml(v any) string {
	argv := as[[]string](v)
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = fmt.Sprintf("%q", a)
	}
	return "[" + strings.Join(q, ", ") + "]"
}
func (commandKind) words() string { return "list of strings: a command and its arguments" }

func (programKind) check(key string, v any) Problems {
	argv := as[[]string](v)
	if len(argv) == 0 {
		return nil
	}
	at := func(i int, format string, args ...any) Problem {
		return Problem{Key: strings.Split(key, "."), Index: i, Message: key + ": " + fmt.Sprintf(format, args...)}
	}
	var ps Problems
	if strings.TrimSpace(argv[0]) == "" {
		ps = append(ps, at(0, "the program is empty"))
	} else if isPlaceholder(argv[0]) {
		ps = append(ps, at(0, "the program comes first, before the placeholders"))
	}
	for i, arg := range argv {
		if arg != Paths && strings.Contains(arg, Paths) {
			ps = append(ps, at(i, "%s must be an argument on its own, as it becomes one argument for each path", Paths))
		}
	}
	return ps
}
func (programKind) toml(v any) string { return commandKind{}.toml(v) }
func (programKind) words() string {
	return "list of strings: a program and its arguments"
}

func (k rangeKind) check(key string, v any) Problems {
	if v == nil {
		return nil // not set
	}
	if n := as[int](v); n < k.Min || n > k.Max {
		return Problems{problem(key, "%s is from %d to %d, not %d", key, k.Min, k.Max, n)}
	}
	return nil
}
func (rangeKind) toml(v any) string { return fmt.Sprintf("%d", v) }
func (k rangeKind) words() string   { return fmt.Sprintf("a number from %d to %d", k.Min, k.Max) }

// fdFlags and fdValueOptions are the options of fd that [finder] args
// may hold: those that change which entries fd lists, and nothing else.
// What fd prints, the pattern and the paths are tfx's, since tfx reads
// what fd prints; so is whether the hidden files are listed, which
// follows the tab. It is a list of what is allowed, not of what is
// refused, so that an option fd adds later, or a short option that
// carries another, is refused until it is known to keep to that.
// fdFlags take no value; fdValueOptions take one, written after =.
var (
	fdFlags = []string{
		"--no-ignore", "--no-ignore-vcs", "--no-ignore-parent", "--no-global-ignore-file", "--no-require-git",
		"--follow", "--one-file-system", "--case-sensitive", "--ignore-case",
	}
	fdValueOptions = []string{
		"--exclude", "--max-depth", "--min-depth", "--exact-depth", "--ignore-file", "--ignore-contain",
		"--size", "--changed-within", "--changed-before", "--extension", "--owner",
	}
)

func (fdArgsKind) check(key string, v any) Problems {
	at := func(i int, format string, args ...any) Problem {
		return Problem{Key: strings.Split(key, "."), Index: i, Message: key + ": " + fmt.Sprintf(format, args...)}
	}
	var ps Problems
	for i, arg := range as[[]string](v) {
		name, value, hasValue := strings.Cut(arg, "=")
		switch {
		case slices.Contains(fdFlags, name) && !hasValue:
		case slices.Contains(fdValueOptions, name) && hasValue && value != "":
		case slices.Contains(fdFlags, name):
			ps = append(ps, at(i, "%s takes no value", name))
		case slices.Contains(fdValueOptions, name):
			ps = append(ps, at(i, "%s takes its value after =, as %s=value: fd would take a word alone as the pattern or a path", name, name))
		default:
			ps = append(ps, at(i, "%q is not an option tfx gives fd: it takes %s, and %s with a value after =; nothing that changes what fd prints, its pattern or where it looks, and no short option", arg, strings.Join(fdFlags, ", "), strings.Join(fdValueOptions, ", ")))
		}
	}
	return ps
}
func (fdArgsKind) toml(v any) string { return commandKind{}.toml(v) }
func (fdArgsKind) words() string {
	return "list of strings: options of fd, among " + codeList(append(slices.Clone(fdFlags), fdValueOptions...))
}

// isPlaceholder reports whether arg holds one of the placeholders.
func isPlaceholder(arg string) bool {
	return slices.ContainsFunc(Placeholders, func(p struct{ Name, Doc string }) bool { return strings.Contains(arg, p.Name) })
}

// Paths is the argument of a command that becomes the paths acted on, one
// argument each.
const Paths = "{paths}"

// Line is the argument, or the part of one, that becomes the line to open
// a file at.
const Line = "{line}"

// Off turns off a setting that takes a path.
const Off = "off"

// Log levels, as the file and TFX_LOG_LEVEL write them.
var logLevels = []string{"debug", "info", "warn", "error"}

var tables = []table{
	{"preview", "The preview of the file under the cursor."},
	{"pane", "How a pane lists a directory. Each new tab starts this way, and each tab changes its own with keys: toggle_hidden shows or hides the hidden files, sort opens the orders to choose from, toggle_tree switches between the list and the tree. The bottom edge of a pane says so when a tab lists otherwise than tfx does by default."},
	{"tabs", "The tabs of each pane, above it: up to nine, each a directory of its own with its own cursor and marks."},
	{"trash", "Sending files to the trash. tfx runs a command for it, since the trash works differently on each system and for each person: gomi, trash-cli's trash-put, macOS's trash."},
	{"rename", "Renaming. r renames the file under the cursor in a box of its own; with files marked it hands them to a command that renames many at once."},
	{"programs", "The programs that open files: the editor (edit) and the default app (open_app). Each is run without a shell. {paths} becomes the paths, one argument each, and {path} the path of the one file acted on; with neither, the paths go at the end. {line} becomes the line to open the file at, which is 1 from a pane, and a program without it is given no line."},
	{"viewer", "The viewer, which shows a whole file over the panes (enter on a file opens it). Its keys are under [keys], among those read in the viewer."},
	{"search", "Searching the names in a pane as they are typed."},
	{"finder", "The finder (finder, f), which lists everything under the directory of the active pane with fd, and narrows the list as you type, by the letters typed in their order; enter goes to what is chosen. It needs fd (https://github.com/sharkdp/fd), and is refused without it. tfx runs fd --color never --print0 --type f --type d, with --hidden where the tab shows the hidden files, so fd leaves out what .gitignore leaves out, as it does by default. On a network volume, fd walks the share itself, outside tfx's limits on reads; closing the finder stops it."},
	{"theme", "The colors. tfx uses the theme's colors alone, not LS_COLORS, so a file looks the same on every terminal."},
	{"log", "The log file, under $XDG_STATE_HOME/tfx/logs (~/.local/state/tfx/logs), and the log area, which shows its latest records under the panes and opens over them on a click, to read each record whole. A failure of what you asked for is logged at error, with what its program wrote to stderr. It names the files each operation acted on, so read it before you paste it anywhere."},
}

var settings = []setting{
	{Key: "preview.position", Kind: enumKind{[]string{"other", "split"}}, Value: func(f File) any { return f.Preview.Position },
		Doc: `Where the preview is shown: "other" in place of the other pane, "split" below both panes.`},
	{Key: "pane.show_hidden", Kind: boolKind{}, Value: func(f File) any { return f.Pane.ShowHidden },
		Doc: `Show the hidden files: those whose names start with a dot. Files a stopped tfx left behind are shown either way.`},
	{Key: "pane.sort", Kind: enumKind{SortOrders}, Value: func(f File) any { return f.Pane.Sort },
		Doc: `What the rows are ordered by: "name", "modified" (the newest first), "size" (the largest first), or "extension". Rows that are the same by it go by name.`},
	{Key: "pane.sort_reverse", Kind: boolKind{}, Value: func(f File) any { return f.Pane.SortReverse },
		Doc: `Turn the order around.`},
	{Key: "pane.dirs_first", Kind: boolKind{}, Value: func(f File) any { return f.Pane.DirsFirst },
		Doc: `List the directories before the files, each in the order; with false they are among the files.`},
	{Key: "pane.view", Kind: enumKind{Views}, Value: func(f File) any { return f.Pane.View },
		Doc: `How a tab shows its directory: "list" its entries, "tree" its entries with the directories opened in place under them, each level in the tab's order. In the tree, unfold opens the directory under the cursor in place and fold folds it, while open makes it the tab's directory.`},
	{Key: "tabs.show_numbers", Kind: boolKind{}, Value: func(f File) any { return f.Tabs.ShowNumbers },
		Doc: `Put each tab's number before its name: the keys of tab_1 to tab_9 (1 to 9) show the tab of that number.`},
	{Key: "tabs.new_dir", Kind: enumKind{[]string{"current", "home", "start"}}, Value: func(f File) any { return f.Tabs.NewDir },
		Doc: `The directory a new tab opens: "current" that of the tab shown, "home" the home directory, "start" the one tfx started in.`},
	{Key: "trash.command", Kind: commandKind{}, Value: func(f File) any { return f.Trash.Command }, Example: `["gomi", "{paths}"]`,
		Doc: `The command that sends files to the trash, and its arguments. {paths} becomes the paths, one argument each. It is run without a shell. With none set, the trash key does nothing but say so: deleting instead could not be undone.`},
	{Key: "rename.bulk_command", Kind: commandKind{}, Value: func(f File) any { return f.Rename.BulkCommand }, Example: `["naminator", "{paths}"]`,
		Doc: `The command that renames the marked files, and its arguments. With files marked, r runs it with the terminal handed over until it ends, in the directory the files are in (the pane's when they are in several, as in a tree), and reads both panes again. {paths} becomes the full paths of the marked files, one argument each, and {dir} and {other} the directory it runs in and the other pane's. It is run without a shell. It works with any tool that takes the files as arguments, as naminator, vidir or mmv. The command does the renaming, so tfx's guarantee that a rename never replaces a file at the destination does not reach it: what happens to a file put there in the meantime is the tool's. It is not run while jobs run, nor inside a zip. With none set, r with files marked does nothing but say so.`},
	{Key: "programs.editor", Kind: programKind{}, Value: func(f File) any { return f.Programs.Editor }, Example: `["nvim", "+{line}", "{paths}"]`,
		Doc: `The editor, and its arguments. With none set, it is $VISUAL, then $EDITOR, then vi, each given the paths at the end and no line.`},
	{Key: "programs.open", Kind: programKind{}, Value: func(f File) any { return f.Programs.Open }, Example: `["xdg-open", "{paths}"]`,
		Doc: `The program that opens a file with its app, and its arguments. It is run once for each file. With none set, it is the system's: open on macOS, xdg-open elsewhere.`},
	{Key: "viewer.line_numbers", Kind: boolKind{}, Value: func(f File) any { return f.Viewer.LineNumbers },
		Doc: `Show the line numbers in the viewer when it opens. toggle_numbers shows and hides them while a file is open.`},
	{Key: "search.migemo_dict", Kind: offPathKind{}, Value: func(f File) any { return f.Search.MigemoDict },
		Doc: `A migemo dictionary, so that a search typed in romaji finds Japanese names, or "off". It is C/Migemo's migemo-dict in UTF-8, which the cmigemo package installs (share/migemo/utf-8/migemo-dict); ~ is the home directory.`},
	{Key: "finder.args", Kind: fdArgsKind{}, Value: func(f File) any { return f.Finder.Args },
		Doc: `Options added to the fd command, as ["--no-ignore"] to list what .gitignore leaves out, or ["--exclude=node_modules"]. Only options that change which entries fd lists are taken, long ones, a value after =: the command itself is tfx's, since tfx reads what fd prints, and whether the hidden files are listed follows the tab (toggle_hidden). Any other option, and every short one, is refused.`},
	{Key: "theme.dark", Kind: enumKind{theme.Names()}, Value: func(f File) any { return f.Theme.Dark },
		Doc: `The theme on a dark terminal background.`},
	{Key: "theme.light", Kind: enumKind{theme.Names()}, Value: func(f File) any { return f.Theme.Light },
		Doc: `The theme on a light terminal background.`},
	{Key: "log.level", Kind: enumKind{logLevels}, Value: func(f File) any { return f.Log.Level },
		Doc: `What is written to the log file. --debug and TFX_LOG_LEVEL win over it.`},
	{Key: "log.rows", Kind: rangeKind{0, MaxLogRows}, Value: func(f File) any { return optional(f.Log.Rows) }, Example: `6`,
		Doc: `How many records the log area shows, or 0 to start with it hidden. With none set, it takes a fifth of the screen's height, and 4 records at least; a hidden one is shown so by toggle_log. toggle_log shows and hides it; a terminal of fewer than 20 rows never shows it.`},
}

// checkSettings checks every setting of f against its kind.
func checkSettings(f File) Problems {
	var ps Problems
	for _, s := range settings {
		ps = append(ps, s.Kind.check(s.Key, s.Value(f))...)
	}
	return ps
}

// Manual is every setting at its default, commented out, with what it
// does: what tfx config reference prints, to copy a setting from. keys is
// the [keys] part, which the keymap knows.
func Manual(keys string) string {
	def := Default()
	var b strings.Builder
	b.WriteString(manualHead)
	for _, t := range tables {
		fmt.Fprintf(&b, "\n%s# [%s]\n", comment(t.Doc), t.Name)
		for _, s := range settings {
			table, key := splitKey(s.Key)
			if table != t.Name {
				continue
			}
			v := s.Example
			if v == "" {
				v = s.Kind.toml(s.Value(def))
			}
			fmt.Fprintf(&b, "#\n%s# %s = %s\n", comment(s.Doc), key, v)
		}
	}
	fmt.Fprintf(&b, "\n%s#\n%s", comment(actionsDoc), commented(actionsExample))
	fmt.Fprintf(&b, "\n%s# [keys]\n%s", comment(keysDoc), keys)
	return b.String()
}

const manualHead = `# Every setting of tfx at its default, commented out. Copy what you want
# to change into ~/.config/tfx/config.toml and change it there: a setting
# left out takes its default, and follows it when a later version changes
# it.
`

// Placeholders are what an argument of [[actions]] run may hold, with
// what each becomes. Paths is an argument on its own; the others may be
// part of one.
var Placeholders = []struct{ Name, Doc string }{
	{"{path}", "the path of the file under the cursor"},
	{"{name}", "its name"},
	{"{dir}", "the directory the files acted on are in, where the command runs; in a tree, where they may be in a directory open under the pane's, the pane's directory when they are in several"},
	{"{other}", "the directory of the other pane"},
	{Paths, "the paths of the marked files, or of the file under the cursor, one argument each"},
	{Line, "the line to open the file at, which is 1 from a pane"},
}

// checkActions reports what is wrong with [[actions]]: a missing name or
// program, a name used twice, a placeholder as the program, and {paths}
// inside a longer argument, where it cannot become many arguments. Other
// braces are left as they are, as awk's {print}.
func checkActions(as []Action) Problems {
	var ps Problems
	at := func(i int, key string, index int, format string, args ...any) {
		ps = append(ps, Problem{Key: []string{"actions", key}, Element: i + 1, Index: index, Message: fmt.Sprintf(format, args...)})
	}
	seen := map[string]bool{}
	for i, a := range as {
		switch name := strings.TrimSpace(a.Name); {
		case name == "":
			ps = append(ps, Problem{Key: []string{"actions"}, Element: i + 1, Index: -1, AtKey: true, Message: "an action needs a name"})
		case seen[name]:
			at(i, "name", -1, "actions: %q is the name of an earlier action", name)
		default:
			seen[name] = true
		}
		if len(a.Run) == 0 || strings.TrimSpace(a.Run[0]) == "" {
			ps = append(ps, Problem{Key: []string{"actions"}, Element: i + 1, Index: -1, AtKey: true, Message: fmt.Sprintf("actions: %q needs run, the program and its arguments", a.Name)})
			continue
		}
		if isPlaceholder(a.Run[0]) {
			at(i, "run", 0, "actions.run: the program comes first, before the placeholders")
		}
		for j, arg := range a.Run {
			if arg != Paths && strings.Contains(arg, Paths) {
				at(i, "run", j, "actions.run: %s must be an argument on its own, as it becomes one argument for each path", Paths)
			}
		}
	}
	return ps
}

const actionsDoc = `Commands of your own, run on the files of the active pane, in the directory they are in, without a shell, so that a name with spaces stays one argument. Each [[actions]] has a name, which the command palette (ctrl+p) runs it by; key, a key that runs it from a pane, which may not be one a pane already reads (free it under [keys] first); run, the program and its arguments; interactive = true to give it the terminal until it ends, as an editor needs; and confirm = true to be asked first. With files marked, an action runs on them, and one that takes {path} or {name}, a single file, is refused. In a tree, files marked in several directories run in the pane's directory, and an action that takes {name} is refused. Braces that are not one of these, as awk's {print}, are left as they are.`

const actionsExample = `[[actions]]
key = "z"
name = "zip the marked files"
run = ["zip", "-r", "archive.zip", "{paths}"]
confirm = true
`

const keysDoc = `The keys of each action, by the action's name: a key, a list of keys, or [] to leave the action with none. Keys are written as Bubble Tea reads them: "a", "A", "enter", "ctrl+p". A key set for an action is taken from the action that has it by default. ctrl+c and esc cannot be bound.`

// Reference is the reference page of the settings, in Markdown, made from
// the table: docs/reference/configuration.md.
func Reference(keys string) string {
	def := Default()
	var b strings.Builder
	b.WriteString(referenceHead)
	for _, t := range tables {
		fmt.Fprintf(&b, "\n## [%s]\n\n%s\n", t.Name, t.Doc)
		for _, s := range settings {
			table, _ := splitKey(s.Key)
			if table != t.Name {
				continue
			}
			v, label := s.Example, "Example"
			if v == "" {
				v, label = s.Kind.toml(s.Value(def)), "Default"
			}
			fmt.Fprintf(&b, "\n### %s\n\n%s · %s: `%s`\n\n%s\n", s.Key, s.Kind.words(), label, v, s.Doc)
		}
	}
	fmt.Fprintf(&b, "\n## [[actions]]\n\n%s\n\n| Placeholder | Becomes |\n|---|---|\n", actionsDoc)
	for _, p := range Placeholders {
		fmt.Fprintf(&b, "| `%s` | %s |\n", p.Name, p.Doc)
	}
	fmt.Fprintf(&b, "\nExample:\n\n```toml\n%s```\n", actionsExample)
	fmt.Fprintf(&b, "\n## [keys]\n\n%s\n\n%s", keysDoc, keys)
	return b.String()
}

const referenceHead = `<!-- Made from internal/config/settings.go and internal/tui/keymap/keymap.go by go test ./internal/app -run TestReference -update. Do not edit. -->

# Configuration

tfx reads ` + "`$XDG_CONFIG_HOME/tfx/config.toml`" + ` (` + "`~/.config/tfx/config.toml`" + `). It writes the file on the first run with no setting in it: a setting left out takes its default. ` + "`tfx config reference`" + ` prints every setting at its default.

A mistake stops tfx with where it is, as ` + "`file:line:col`" + `, and the line marked.
`

// commented is text with each line commented out.
func commented(text string) string {
	var b strings.Builder
	for l := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		b.WriteString("# " + l + "\n")
	}
	return b.String()
}

// comment is text as comment lines of the manual, wrapped at 76 columns.
func comment(text string) string {
	var b strings.Builder
	line := "#"
	for w := range strings.FieldsSeq(text) {
		if len(line)+1+len(w) > 76 {
			b.WriteString(line + "\n")
			line = "#"
		}
		line += " " + w
	}
	b.WriteString(line + "\n")
	return b.String()
}

// splitKey is a setting's key as its table and its name in the table.
func splitKey(k string) (table, key string) {
	i := strings.LastIndex(k, ".")
	if i < 0 {
		return "", k
	}
	return k[:i], k[i+1:]
}

// as is v, a setting's value, as the type its kind takes. The table pairs
// every kind with a value of that type, so another type is a mistake in the
// table and panics.
// optional is the value p points to, or nil when the setting is not set.
func optional[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func as[T any](v any) T {
	t, ok := v.(T)
	if !ok {
		panic(fmt.Sprintf("config: a setting's value is %T, not %T", v, t))
	}
	return t
}

func codeList(vs []string) string {
	q := make([]string, len(vs))
	for i, v := range vs {
		q[i] = "`" + v + "`"
	}
	return strings.Join(q, ", ")
}

// oneOf reports v at setting when it is not one of values, naming the
// closest when there is one.
func oneOf(setting, v string, values []string) Problems {
	if slices.Contains(values, v) {
		return nil
	}
	msg := fmt.Sprintf("%s is one of %s, not %q", setting, quoteList(values), v)
	if c, ok := near.Closest(v, values); ok {
		msg += fmt.Sprintf("; did you mean %q?", c)
	}
	return Problems{problem(setting, "%s", msg)}
}

func quoteList(vs []string) string {
	q := make([]string, len(vs))
	for i, v := range vs {
		q[i] = fmt.Sprintf("%q", v)
	}
	return strings.Join(q, ", ")
}

func problem(setting, format string, args ...any) Problem {
	return Problem{Key: strings.Split(setting, "."), Index: -1, Message: fmt.Sprintf(format, args...)}
}
