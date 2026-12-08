<!-- Made from internal/config/settings.go and internal/tui/keymap/keymap.go by go test ./internal/app -run TestReference -update. Do not edit. -->

# Configuration

tfx reads `$XDG_CONFIG_HOME/tfx/config.toml` (`~/.config/tfx/config.toml`). It writes the file on the first run with no setting in it: a setting left out takes its default. `tfx config reference` prints every setting at its default.

A mistake stops tfx with where it is, as `file:line:col`, and the line marked.

## [preview]

The preview of the file under the cursor.

### preview.position

one of `other`, `split` · Default: `"other"`

Where the preview is shown: "other" in place of the other pane, "split" below both panes.

## [pane]

How a pane lists a directory. Each new tab starts this way, and each tab changes its own with keys: toggle_hidden shows or hides the hidden files, sort opens the orders to choose from, toggle_tree switches between the list and the tree. The bottom edge of a pane says so when a tab lists otherwise than tfx does by default.

### pane.show_hidden

`true` or `false` · Default: `false`

Show the hidden files: those whose names start with a dot. Files a stopped tfx left behind are shown either way.

### pane.sort

one of `name`, `modified`, `size`, `extension` · Default: `"name"`

What the rows are ordered by: "name", "modified" (the newest first), "size" (the largest first), or "extension". Rows that are the same by it go by name.

### pane.sort_reverse

`true` or `false` · Default: `false`

Turn the order around.

### pane.dirs_first

`true` or `false` · Default: `true`

List the directories before the files, each in the order; with false they are among the files.

### pane.view

one of `list`, `tree` · Default: `"list"`

How a tab shows its directory: "list" its entries, "tree" its entries with the directories opened in place under them, each level in the tab's order. In the tree, unfold opens the directory under the cursor in place and fold folds it, while open makes it the tab's directory.

## [tabs]

The tabs of each pane, above it: up to nine, each a directory of its own with its own cursor and marks.

### tabs.show_numbers

`true` or `false` · Default: `true`

Put each tab's number before its name: the keys of tab_1 to tab_9 (1 to 9) show the tab of that number.

### tabs.new_dir

one of `current`, `home`, `start` · Default: `"current"`

The directory a new tab opens: "current" that of the tab shown, "home" the home directory, "start" the one tfx started in.

## [trash]

Sending files to the trash. tfx runs a command for it, since the trash works differently on each system and for each person: gomi, trash-cli's trash-put, macOS's trash.

### trash.command

list of strings: a command and its arguments · Example: `["gomi", "{paths}"]`

The command that sends files to the trash, and its arguments. {paths} becomes the paths, one argument each. It is run without a shell. With none set, the trash key does nothing but say so: deleting instead could not be undone.

## [rename]

Renaming. r renames the file under the cursor in a box of its own; with files marked it hands them to a command that renames many at once.

### rename.bulk_command

list of strings: a command and its arguments · Example: `["naminator", "{paths}"]`

The command that renames the marked files, and its arguments. With files marked, r runs it with the terminal handed over until it ends, in the directory the files are in (the pane's when they are in several, as in a tree), and reads both panes again. {paths} becomes the full paths of the marked files, one argument each, and {dir} and {other} the directory it runs in and the other pane's. It is run without a shell. It works with any tool that takes the files as arguments, as naminator, vidir or mmv. The command does the renaming, so tfx's guarantee that a rename never replaces a file at the destination does not reach it: what happens to a file put there in the meantime is the tool's. It is not run while jobs run, nor inside a zip. With none set, r with files marked does nothing but say so.

## [programs]

The programs that open files: the editor (edit) and the default app (open_app). Each is run without a shell. {paths} becomes the paths, one argument each, and {path} the path of the one file acted on; with neither, the paths go at the end. {line} becomes the line to open the file at, which is 1 from a pane, and a program without it is given no line.

### programs.editor

list of strings: a program and its arguments · Example: `["nvim", "+{line}", "{paths}"]`

The editor, and its arguments. With none set, it is $VISUAL, then $EDITOR, then vi, each given the paths at the end and no line.

### programs.open

list of strings: a program and its arguments · Example: `["xdg-open", "{paths}"]`

The program that opens a file with its app, and its arguments. It is run once for each file. With none set, it is the system's: open on macOS, xdg-open elsewhere.

## [viewer]

The viewer, which shows a whole file over the panes (enter on a file opens it). Its keys are under [keys], among those read in the viewer.

### viewer.line_numbers

`true` or `false` · Default: `false`

Show the line numbers in the viewer when it opens. toggle_numbers shows and hides them while a file is open.

## [search]

Searching the names in a pane as they are typed.

### search.migemo_dict

path, or `"off"` · Default: `"off"`

A migemo dictionary, so that a search typed in romaji finds Japanese names, or "off". It is C/Migemo's migemo-dict in UTF-8, which the cmigemo package installs (share/migemo/utf-8/migemo-dict); ~ is the home directory.

## [finder]

The finder (finder, f), which lists everything under the directory of the active pane with fd, and narrows the list as you type, by the letters typed in their order; enter goes to what is chosen. It needs fd (https://github.com/sharkdp/fd), and is refused without it. tfx runs fd --color never --print0 --type f --type d, with --hidden where the tab shows the hidden files, so fd leaves out what .gitignore leaves out, as it does by default. On a network volume, fd walks the share itself, outside tfx's limits on reads; closing the finder stops it.

### finder.args

list of strings: options of fd, among `--no-ignore`, `--no-ignore-vcs`, `--no-ignore-parent`, `--no-global-ignore-file`, `--no-require-git`, `--follow`, `--one-file-system`, `--case-sensitive`, `--ignore-case`, `--exclude`, `--max-depth`, `--min-depth`, `--exact-depth`, `--ignore-file`, `--ignore-contain`, `--size`, `--changed-within`, `--changed-before`, `--extension`, `--owner` · Default: `[]`

Options added to the fd command, as ["--no-ignore"] to list what .gitignore leaves out, or ["--exclude=node_modules"]. Only options that change which entries fd lists are taken, long ones, a value after =: the command itself is tfx's, since tfx reads what fd prints, and whether the hidden files are listed follows the tab (toggle_hidden). Any other option, and every short one, is refused.

## [theme]

The colors. tfx uses the theme's colors alone, not LS_COLORS, so a file looks the same on every terminal.

### theme.dark

one of `default`, `latte` · Default: `"default"`

The theme on a dark terminal background.

### theme.light

one of `default`, `latte` · Default: `"latte"`

The theme on a light terminal background.

## [log]

The log file, under $XDG_STATE_HOME/tfx/logs (~/.local/state/tfx/logs), and the log area, which shows its latest records under the panes and opens over them on a click, to read each record whole. A failure of what you asked for is logged at error, with what its program wrote to stderr. It names the files each operation acted on, so read it before you paste it anywhere.

### log.level

one of `debug`, `info`, `warn`, `error` · Default: `"info"`

What is written to the log file. --debug and TFX_LOG_LEVEL win over it.

### log.rows

a number from 0 to 10 · Example: `6`

How many records the log area shows, or 0 to start with it hidden. With none set, it takes a fifth of the screen's height, and 4 records at least; a hidden one is shown so by toggle_log. toggle_log shows and hides it; a terminal of fewer than 20 rows never shows it.

## [[actions]]

Commands of your own, run on the files of the active pane, in the directory they are in, without a shell, so that a name with spaces stays one argument. Each [[actions]] has a name, which the command palette (ctrl+p) runs it by; key, a key that runs it from a pane, which may not be one a pane already reads (free it under [keys] first); run, the program and its arguments; interactive = true to give it the terminal until it ends, as an editor needs; and confirm = true to be asked first. With files marked, an action runs on them, and one that takes {path} or {name}, a single file, is refused. In a tree, files marked in several directories run in the pane's directory, and an action that takes {name} is refused. Braces that are not one of these, as awk's {print}, are left as they are.

| Placeholder | Becomes |
|---|---|
| `{path}` | the path of the file under the cursor |
| `{name}` | its name |
| `{dir}` | the directory the files acted on are in, where the command runs; in a tree, where they may be in a directory open under the pane's, the pane's directory when they are in several |
| `{other}` | the directory of the other pane |
| `{paths}` | the paths of the marked files, or of the file under the cursor, one argument each |
| `{line}` | the line to open the file at, which is 1 from a pane |

Example:

```toml
[[actions]]
key = "z"
name = "zip the marked files"
run = ["zip", "-r", "archive.zip", "{paths}"]
confirm = true
```

## [keys]

The keys of each action, by the action's name: a key, a list of keys, or [] to leave the action with none. Keys are written as Bubble Tea reads them: "a", "A", "enter", "ctrl+p". A key set for an action is taken from the action that has it by default. ctrl+c and esc cannot be bound.

### Everywhere

| Action | Keys | Does |
|---|---|---|
| `quit` | `q` | quit |
| `help` | `?` | keys |
| `palette` | `ctrl+p` | commands |
| `preview` | `v` | preview |
| `drives` | `L` | drives |
| `jobs` | `J` | jobs |
| `toggle_log` | `ctrl+l` | log |

### Moving, everywhere

| Action | Keys | Does |
|---|---|---|
| `up` | `up`, `k` | up |
| `down` | `down`, `j` | down |
| `top` | `home`, `g` | top |
| `bottom` | `end`, `G` | bottom |
| `page_up` | `pgup`, `ctrl+u` | page up |
| `page_down` | `pgdown`, `ctrl+d` | page down |

### In a pane

| Action | Keys | Does |
|---|---|---|
| `open` | `enter` | open |
| `unfold` | `l`, `right` | unfold |
| `parent` | `backspace` | parent |
| `fold` | `h`, `left` | fold |
| `switch_pane` | `tab` | pane |
| `mark` | `space` | mark |
| `copy` | `c` | copy |
| `move` | `m` | move |
| `trash` | `d` | trash |
| `delete` | `D` | delete |
| `rename` | `r` | rename |
| `mkdir` | `K` | make a directory |
| `extract` | `U` | extract |
| `edit` | `e` | editor |
| `open_app` | `O` | default app |
| `quick_look` | `p` | Quick Look |
| `copy_path` | `Y` | copy path |
| `retry` | `R` | retry |
| `search` | `/` | search |
| `search_next` | `n` | next match |
| `finder` | `f` | find |
| `toggle_hidden` | `.` | hidden files |
| `sort` | `s` | sort |
| `toggle_tree` | `T` | tree |
| `new_tab` | `t` | new tab |
| `close_tab` | `x` | close tab |
| `next_tab` | `]` | next tab |
| `prev_tab` | `[` | previous tab |
| `tab_1` | `1` | tab 1 |
| `tab_2` | `2` | tab 2 |
| `tab_3` | `3` | tab 3 |
| `tab_4` | `4` | tab 4 |
| `tab_5` | `5` | tab 5 |
| `tab_6` | `6` | tab 6 |
| `tab_7` | `7` | tab 7 |
| `tab_8` | `8` | tab 8 |
| `tab_9` | `9` | tab 9 |

### In the viewer

| Action | Keys | Does |
|---|---|---|
| `find` | `/` | search |
| `find_next` | `n` | next match |
| `find_prev` | `N` | previous match |
| `toggle_wrap` | `w` | wrap |
| `scroll_left` | `left`, `h` | scroll left |
| `scroll_right` | `right`, `l` | scroll right |
| `toggle_numbers` | `#` | line numbers |
| `goto_line` | `:` | go to line |
| `edit_here` | `e` | editor at this line |

### In a popup that lists things

| Action | Keys | Does |
|---|---|---|
| `choose` | `enter` | choose |

### In a popup that asks yes or no

| Action | Keys | Does |
|---|---|---|
| `confirm` | `y` | yes |

### When a job finds a file already there

| Action | Keys | Does |
|---|---|---|
| `overwrite` | `o` | overwrite |
| `skip` | `s` | skip |
| `keep_both` | `r` | keep both |

### In the list of jobs

| Action | Keys | Does |
|---|---|---|
| `stop_job` | `x` | stop |

### In the list of volumes

| Action | Keys | Does |
|---|---|---|
| `add_place` | `a` | add a place |
| `remove_place` | `d` | remove a place |

### In a text box

| Action | Keys | Does |
|---|---|---|
| `accept` | `enter` | accept |
| `erase` | `backspace` | erase |
| `erase_word` | `ctrl+w` | erase word |
