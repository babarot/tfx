# ADR-027: A failure the user asked for is logged at error, with its program's words

## Status

Accepted

## Context

Every failure was logged at warn: a file operation, a command, Quick Look or the finder that failed, as much as a directory watched by polling or a layout not saved. The level could not tell a failure of what the user asked for from a lesser trouble around it, so neither the log file nor the log area could be searched by it.

A program that failed was told of by the last three lines of its stderr, joined into the error, and only the end of stderr was kept. A program can say why it failed at the start of a long output: an uncaught Objective-C exception writes its reason, then a stack of dozens of lines, so the reason was lost and the error held pieces of the stack.

## Decision

- A failure of what the user asked for (a file operation, a command, Quick Look, the finder) is logged at error. Warn is for a trouble the user did not ask about: a fallback taken, a state not kept, something left out.
- The error of a program that failed says in one line why: the reason of an uncaught exception when stderr has one, else the last line of stderr. The start of stderr is kept as well as its end for this, both bounded, so that a reason before a long stack is found ([command_test.go](../../internal/command/command_test.go)).
- The log records a few lines of that stderr under the attribute `stderr`, one a line: the reason's line and the last ones, with `…` for those left out. The error stays one line, under `err`.

## Alternatives

- Keep every failure at warn. The log could not be searched for the failures the user saw.
- Log the whole of stderr. It is unbounded, and holds more of what the program printed than is needed to tell why it failed.
- Keep only the end of stderr. The reason of an exception is lost before a long stack.

## Consequences

- A new failure that is logged takes its level by this rule, and passes the error's stderr to the log with it when a program failed.
- `stderr` holds what the program wrote, which can name the user's files or quote what it read, as the last lines joined into the error did before. The log is already read with this in mind ([ADR-017](017-file-operations-are-logged-with-their-paths.md)).
