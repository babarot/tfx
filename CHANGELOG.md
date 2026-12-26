# Changelog

## [v0.1.1](https://github.com/babarot/tfx/compare/v0.1.0...v0.1.1) - 2026-12-26

### Bug fixes
- Replace qlmanage with the Quick Look panel by @babarot in https://github.com/babarot/tfx/pull/9
### Improvements
- Make failures readable from the log area by @babarot in https://github.com/babarot/tfx/pull/10
- Size the log area by a share of the screen by @babarot in https://github.com/babarot/tfx/pull/11

## [v0.1.0](https://github.com/babarot/tfx/commits/v0.1.0) - 2026-12-07

The first release of tfx, a two-pane file manager for the terminal after あふｗ (AFXW).

- Panes and tabs
  - Two panes, each with up to nine tabs, with the cursor and marks kept per tab
  - A list view and a tree view per tab (`T`): `l` opens a directory in place, `h` folds it
  - Hidden files per tab (`.`), and an order per tab chosen with `s`
    - By name, time, size or extension, reversed or not, directories first or mixed
  - A parent row, the mouse, and a command palette (`ctrl+p`)
- Files
  - Copy, move, delete, send to the trash and make directories as jobs in the background
    - A job list with a bar, the speed and the time left, and a stop key
    - A question when a file is in the way: overwrite, skip or rename
  - Renames that never replace another file
  - A bulk rename of the marked files by a command of your choice (`[rename] bulk_command`, e.g. naminator)
  - Zip archives opened as read-only directories, copied out of, and extracted
- Finding and viewing
  - Search of the names in a pane as they are typed, with migemo for Japanese names
  - A finder (`f`): what fd finds under a pane, narrowed as you type
  - A preview of the file under the cursor, text and images
  - A viewer with search, wrapping, line numbers and going to a line
  - Quick Look on macOS (`p`)
- Other programs
  - The editor and the default app (`[programs]`), with `e` in the viewer at the line shown
  - Commands of your own from `[[actions]]`, run without a shell
- Volumes
  - The volumes and places on the drives key
  - Network volumes read so that a share that does not answer never stops the screen, with names shown first on Linux
- Configuration
  - Every setting and key in `~/.config/tfx/config.toml`, with a reference printed by `tfx config reference`
  - Themes for dark and light terminals
- Install
  - Homebrew (`brew install babarot/tap/tfx`), babarot/nur-packages, release binaries for macOS and Linux, or `go install`
