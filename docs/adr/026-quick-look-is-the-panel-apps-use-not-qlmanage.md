# ADR-026: Quick Look is the panel apps use, not qlmanage

## Status

Accepted

## Context

tfx showed files in Quick Look by running `qlmanage -p`. `qlmanage` is a tool for debugging Quick Look generators, not a way offered to apps. On macOS 27 it aborts on every movie, local or on a network volume: its movie preview sets a property of AVKit that AVKit refuses in that process, and the exception is not caught. The same movie shows in Finder's Quick Look, in the Quick Look panel opened by a small program through `QLPreviewPanel`, and in the same panel opened by `osascript` through JavaScript for Automation.

[ADR-014](014-commands-run-without-a-shell.md) has Quick Look leave the focus with the terminal, so that keys reach tfx while its window is open, and counted on `qlmanage` to do so. A panel without the focus does not play a movie, and its keys reach the terminal rather than the panel: space and escape cannot close it from there.

## Decision

- Quick Look shows files in the Quick Look panel, `QLPreviewPanel`, the API apps use. tfx calls it through `osascript` running a script that tfx carries ([quicklook.js](../../internal/command/quicklook.js)), with the paths as its arguments, not through a shell: it is a program in the background as ADR-014 describes. `qlmanage` is not run.
- The panel takes the focus while it is open, as Finder's Quick Look does, and answers the keys Finder's answers: closing it, and going to the file before or after. When it closes, the focus is given back to the app that had it, the terminal. Keys reach tfx while the panel is open only once the terminal is chosen again. This replaces the sentence of ADR-014 that says `qlmanage` leaves the focus with the terminal.
- The program ends when the panel is closed, as `qlmanage` did, so that tfx can tell the window is closed. A panel that does not show within a while is a failure.

## Alternatives

- The panel without the focus, as ADR-014 had it. Movies do not play, and the panel cannot be closed with its keys, unlike the Quick Look users know from Finder.
- Keep `qlmanage`. Its behavior is not promised to apps, and it already fails on movies.
- A helper program in Swift or Objective-C shipped with tfx, or cgo in tfx. tfx would need a macOS toolchain and signing to build, and would stop being one Go binary.
- Finder's Quick Look through System Events, sending it a space. It needs the accessibility permission and acts on Finder's selection rather than on tfx's files.
- Opening movies with the default app instead. It starts an app for a glance, and is already the `open_app` action.

## Consequences

- Quick Look rests on JavaScript for Automation and its bridge to Objective-C, which Apple keeps but has not developed for years. If it goes, the panel is to be reached another way; `qlmanage` is not the fallback.
- What the script does in the panel (its keys, its events) is tested by hand on macOS; the tests only cover how tfx runs it.
