# ADR-005: A write never replaces what was not chosen

## Status

Accepted

## Context

Other programs, and other machines on a share, can change the same files while tfx writes. A check of the destination followed by a plain rename lets a file that appears between the two be replaced without a word. On a volume that ignores case, or that returns names in NFD, `README.md` and `readme.md`, or two spellings of one Japanese name, are one file, so comparing the names in a listing misses a conflict.

A copy that fails late is common on shares and external disks: an error first shows in `Sync` or `Close`, after every `Write` has succeeded.

## Decision

Every rule here keeps a source and a destination from being lost in a way the user did not choose. The writes are made in [internal/fs](../../internal/fs/write.go), and decided by [internal/policy](../../internal/policy) ([ADR-001](001-only-the-engine-touches-the-disk.md)).

- A conflict is decided by an `Lstat` of the destination path on its own volume, never by comparing names.
- A file is copied to a temporary name in the destination's directory, `.tfx-tmp-<run>-<n>`, where `<run>` is the run's ID. It is given its name only after `Sync` and `Close` succeed, and only by an exclusive rename (`RENAME_EXCL` on macOS, `RENAME_NOREPLACE` on Linux), which fails when something is there. Such a failure is a conflict, asked again.
- A file of the user's (a source being moved, a file renamed, a destination set aside) is moved only by an exclusive rename, or where there is none by [ADR-009](009-without-an-exclusive-rename-a-held-name-narrows-the-window.md)'s way. Linking a file to its new name and unlinking the old one is kept for tfx's own temporary files: between the two steps, a file another program put at the old name would be unlinked.
- A rename is always exclusive, even when it changes only the case or the normal form of a name. When another file (a hard link included) is at the new name, it is refused, and so is a change of case or form alone on a volume whose exclusive rename refuses it.
- When the user chooses to overwrite, the destination is not replaced by a plain rename. It is swapped out in one step (`RENAME_SWAP`, `RENAME_EXCHANGE`) or moved aside to `.tfx-old-<run>-<n>`, compared with what the user saw (size, modification time, inode), and removed only when they match. When a swapped-out file does not match, it is kept under a `.tfx-old-` name and the user is told where; when a file moved aside does not match, it goes back to its name and nothing is replaced.
- A directory copied onto a directory of the same name is merged file by file; a tree is never replaced. A symbolic link is copied as a link. Device files, FIFOs and sockets are skipped and named. Copying a file onto itself, a directory into itself, or a file onto a directory (or the reverse) is refused.
- Jobs that write to the same destination, or of which one removes what another copies, run one after another. Paths are compared as written.

[write_test.go](../../internal/fs/write_test.go) and [jobs_test.go](../../internal/engine/jobs_test.go) hold these rules with real files, including a file that appears at the destination during a copy and one that changes right before an overwrite.

## Alternatives

- `Lstat` right before a plain rename. A file put at the destination between the two is replaced.
- Comparing names in the listing to find conflicts. It misses them on volumes that ignore case or return NFD names.
- Replacing a directory with the one copied onto it. It deletes the destination's tree without the user seeing what was in it.
- A plain rename when the old and the new name are one file (same inode). For a hard link it silently did nothing, and a file put at the new name after the check could be replaced.

## Consequences

- Every new way of writing goes through the same commit steps in internal/fs; a write that calls `os.Rename` directly breaks the guarantee.
- Two jobs that reach one directory through different symbolic links may run at once. Their temporary names cannot collide, since each is made only if nothing is there.
- A rename done by a command the user names, as a bulk rename tool, is not tfx's write and keeps the guarantees of that tool ([ADR-025](025-a-bulk-rename-is-a-command-that-keeps-its-own-guarantees.md)).
- Access control lists are not copied: a moved file loses them. They are permissions, not content.
- On a volume whose inode numbers change, the comparisons fail on the safe side: an overwrite keeps the old file, and a move keeps its source.
