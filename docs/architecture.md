# Architecture

tfx is split into layers. A package imports only packages of lower layers, and only the outside modules listed for it. The parts of the standard library that reach outside the process (running programs, system calls, the network) each belong to one package, so it is clear where tfx touches the world.

`arch_test.go` holds the table and fails when a package imports what it may not, when a package is not in the table, or when the table allows an import no package makes. The table below is written from it by `go test -run TestArchitectureDoc -update`.

<!-- layers:start -->
| Layer | Package | Does | May import | Outside modules |
|---|---|---|---|---|
| 0 | `internal/model` | The values passed between packages: a directory's entries as read, and the volume they are on | - | - |
| 0 | `internal/logging` | The slog logger, the log file, the attribute keys, and the records kept in memory for the screen | - | - |
| 0 | `internal/version` | The release version, which the release tooling updates | - | - |
| 0 | `internal/near` | The closest of a few names to one mistyped, for a did-you-mean | - | - |
| 0 | `internal/theme` | The color schemes, the only place colors come from | - | - |
| 0 | `internal/migemo` | Finding Japanese names by their reading in romaji, with C/Migemo's dictionary | - | - |
| 0 | `internal/fuzzy` | Narrowing paths by letters typed in their order, ranked as fzf ranks them | - | - |
| 0 | `internal/name` | The name a file is shown by: control characters made visible, then NFC | - | `golang.org/x/text` |
| 0 | `internal/tui/statusline` | What the status line shows, and for how long | - | - |
| 1 | `internal/config` | Reading the config file and reporting its mistakes where they are | `internal/near`, `internal/theme` | `github.com/pelletier/go-toml/v2` |
| 1 | `internal/tui/keymap` | Keys bound to actions by name | `internal/near` | - |
| 1 | `internal/policy` | What a file operation may do, decided from facts alone: how a rename is done, which names a file can have | `internal/model` | `golang.org/x/text` |
| 1 | `internal/command` | Running other programs without a shell: the commands the config file names, such as the trash command, and fd for the finder | `internal/model` | - |
| 1 | `internal/preview` | What a preview shows of a file's head: highlighted text, a hex dump, an image in half blocks or encoded for the terminal to draw | `internal/name`, `internal/theme` | `github.com/alecthomas/chroma/v2`, `github.com/charmbracelet/x/ansi`, `golang.org/x/image` |
| 2 | `internal/archive` | Reading zip files, whose inside is shown as a read-only directory, with their names made safe | `internal/model` | `golang.org/x/text` |
| 2 | `internal/store` | What tfx remembers between runs, in files of its own: where the screen was split, and the places | - | - |
| 2 | `internal/fs` | Reading and changing the file system: a directory's entries (getattrlistbulk on macOS), the volume a path is on and the volumes mounted, watching a directory for changes, and renaming without replacing | `internal/model` | `github.com/fsnotify/fsnotify`, `golang.org/x/sys/unix` |
| 3 | `internal/engine` | What tfx knows of the directories on screen, and the one place that reads and changes them: generations, limits on reads at once, watches and polls, renames, and the finder's listing | `internal/logging`, `internal/model`, `internal/policy` | - |
| 4 | `internal/tui` | The screen: the two panes, the log area, the status line, the popups, the finder and the mouse | `internal/command`, `internal/engine`, `internal/fuzzy`, `internal/logging`, `internal/migemo`, `internal/model`, `internal/name`, `internal/policy`, `internal/preview`, `internal/theme`, `internal/tui/keymap`, `internal/tui/statusline` | `charm.land/bubbletea/v2`, `charm.land/lipgloss/v2`, `github.com/charmbracelet/ultraviolet`, `github.com/charmbracelet/x/ansi` |
| 5 | `internal/app` | Putting it together: flags, the config file, the log, the keymap, the engine, and starting the screen | `internal/archive`, `internal/command`, `internal/config`, `internal/engine`, `internal/fs`, `internal/logging`, `internal/migemo`, `internal/model`, `internal/store`, `internal/tui`, `internal/tui/keymap`, `internal/version` | - |
| 6 | `main` | Calls app.Run | `internal/app` | - |
| 4 | `demo/internal/recording` | What the demo runs on: a made-up home directory with fixed contents and times, shown at /home/demo | `internal/fs`, `internal/model` | - |
| 6 | `demo` | Runs the real screen and engine on the made-up home directory, for recording the README with VHS | `demo/internal/recording`, `internal/engine`, `internal/logging`, `internal/tui`, `internal/tui/keymap` | - |

Standard library packages that reach outside the process:

| Package | Only in |
|---|---|
| `net` | none |
| `net/http` | none |
| `os/exec` | `internal/command` |
| `syscall` | `demo`, `internal/command`, `internal/fs` |
<!-- layers:end -->

## Rules

- State is passed down, never kept in a package variable: the logger, the config and the keymap are made in `internal/app` and given to what needs them. `slog.SetDefault` is not used.
- An interface is defined where it is used, so a test can give a made-up one.
- The screen never compares key strings: it asks the keymap whether a key press is an action's (`keymap.Map.Matches`), so every key can be changed in the config file.
- Colors come from `internal/theme` alone.
