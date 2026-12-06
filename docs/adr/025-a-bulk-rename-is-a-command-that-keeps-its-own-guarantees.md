# ADR-025: A bulk rename is a command that keeps its own guarantees

## Status

Accepted

## Context

A rename of one file is tfx's own: it is an exclusive rename that never replaces what is at the destination ([ADR-005](005-a-write-never-replaces-what-was-not-chosen.md)). Renaming many files at once, by a pattern or in an editor, is work that tools such as naminator, vidir and mmv already do, each in its own way. They need the terminal, and they check the destination and then rename, so a file put there in between can be replaced.

A bulk rename inside tfx would be a second implementation of what these tools do, and tfx would have to choose for everyone which way of naming many files is the right one.

## Decision

- With files marked, rename runs the command of `[rename] bulk_command`, with the terminal handed over until it ends, on the full paths of the marked files. It is run as [ADR-014](014-commands-run-without-a-shell.md) says, and both panes are read again when it ends. tfx has no bulk rename of its own and names no tool in its code, as it names no trash tool ([ADR-010](010-the-trash-is-a-command-the-user-names.md)).
- What the command does to the files is the command's: tfx's guarantee of an exclusive rename ends where its own rename ends. This is the same as for `[[actions]]` and the trash command, and tfx does not promise what happens inside a program. A user who needs the guarantee renames one file at a time.
- It is refused while a job runs. The jobs cannot be shown while the terminal is handed over, and the command and a copy or a move could act on the same files, with none of the checks the engine makes between jobs ([ADR-005](005-a-write-never-replaces-what-was-not-chosen.md)).
- It is refused inside a zip, whose files are not on the disk ([ADR-015](015-a-zip-is-a-read-only-directory-with-its-names-made-safe.md)), and when no command is set. It never falls back to renaming one file for the marked ones, which would act on what was not chosen.
- Rename without marks stays tfx's own, one file in a box of its own.

## Alternatives

- A bulk rename built into tfx. It repeats what the tools do, and ties tfx to one way of naming.
- A command that tfx would give the same guarantee by renaming itself from what the tool prints. The tools do not print their result in a form a program can read, and rereading the panes shows the result.

## Consequences

- A user has to set the command before marked files can be renamed.
- The setting is checked as the other commands are, and must hold `{paths}` as an argument on its own.
- A change that lets other work run while the command has the terminal has to settle again how the jobs and the command are kept from acting on the same files.
