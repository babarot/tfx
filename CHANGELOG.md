# Changelog

## [v0.1.0](https://github.com/babarot/tfx/commits/v0.1.0) - 2026-12-07

The first release: a two-pane file manager for the terminal, after あふｗ (AFXW).

### New Features
- Two panes, each with up to nine tabs of its own, with the cursor and marks kept per tab
- A tree view per tab (`T`), opening directories in place with `l` and folding them with `h`
- Hidden files shown per tab (`.`), and an order per tab chosen with `s`: name, time, size or extension, reversed or not, directories first or mixed
- Copy, move, delete, trash and make directories as jobs in the background, with a bar, speed and time left in the job list, and a question when a file is in the way
- Renames that never replace another file, and a bulk rename command of your choice for marked files (`[rename] bulk_command`, e.g. naminator)
- A preview of the file under the cursor, and a viewer with search, wrapping, line numbers, going to a line, and opening the editor at the line shown
- A finder (`f`) that lists what fd finds under a pane and narrows it as you type
- Search of the names in a pane as they are typed, with migemo for Japanese names
- Zip archives opened as read-only directories, copied out of, and extracted
- Quick Look on macOS (`p`)
- Your own commands from `[[actions]]`, and the editor and the default app from `[programs]`
- Network volumes read so that a share that does not answer never stops the screen, with names shown first on Linux
- The volumes and places on the drives key, a command palette (`ctrl+p`), the mouse, and keys you can set in the config file
- Releases with tagpr and GoReleaser, to Homebrew and babarot/nur-packages
