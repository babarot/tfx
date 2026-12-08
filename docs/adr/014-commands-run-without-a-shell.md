# ADR-014: Commands run without a shell

## Status

Accepted
Partly replaced by ADR-026

## Context

tfx runs programs: the trash command, commands the user defines under `[[actions]]`, the editor, the system's default app, and on macOS `qlmanage` for Quick Look. They get file names, which can hold spaces, quotes and shell metacharacters. Through a shell, such a name splits into several arguments or runs as a command.

A program can also start children of its own, which outlive it when only the program is stopped.

## Decision

- Every program tfx runs is run by [internal/command](../../internal/command), without a shell; `os/exec` is reached from nowhere else ([arch_test.go](../../arch_test.go)).
- The placeholders of a command are replaced argument by argument, so a file name stays one argument. A list of paths is replaced only as an argument of its own, and what a path holds is never replaced again. An action whose arguments would pass the system's limit is refused with the reason, since splitting it could change what it means.
- An action runs in the directory its files are in when they share one, else in the active pane's ([ADR-023](023-a-tree-acts-only-on-what-it-has-read-of-the-same-directory.md)).
- Each program that runs in the background (the trash, actions that are not interactive, the default app) runs in a process group of its own, and stopping it kills the whole group.
- Quick Look is a program in the background that is not a command to wait for: it runs until the user closes its window, so it has a context of its own, apart from the other commands', and is not counted among those running. One window is open at a time: showing other files stops the first one and waits for it to end, and showing the same files again closes it. A window stopped is waited for before the next one opens. tfx stops it and waits for it, for a moment at most, whenever the screen returns, on a quit or on ctrl+c or SIGTERM, since it is in a process group of its own and would outlive tfx. A hangup kills tfx before that, and the window stays until it is closed. `qlmanage` leaves the focus with the terminal, so keys reach tfx while its window is open (replaced by [ADR-026](026-quick-look-is-the-panel-apps-use-not-qlmanage.md)).
- A command that needs the terminal (`interactive`, the editor, and the bulk rename of [ADR-025](025-a-bulk-rename-is-a-command-that-keeps-its-own-guarantees.md)) is given it, and tfx's screen comes back when it ends. It stays in tfx's process group, so that the terminal's job control and signals reach it as they would from a shell; tfx does not stop it. Images drawn by the terminal are taken down first, and keys and the mouse are ignored until it ends.

[action_test.go](../../internal/command/action_test.go) holds the replacing and the stopping of a group.

## Alternatives

- `sh -c` with the paths quoted. Quoting has to be right for every shell and every name, and one mistake runs a name as a command.

## Consequences

- A pipe or a redirection in an action is written as an explicit `sh -c` of the user's own, quoting included.
- An argument cannot hold the text of a placeholder literally (a jq expression with `{name}`); no way to escape it is offered.
