# ADR-008: An unknown outcome is reported, not cleaned up

## Status

Accepted

## Context

On NFS and SMB, a rename can take effect on the server while its reply is lost, so the client gets an error for a step that happened. A job that cleans up after such an error (undoing a swap, removing what it set aside) or tries the step again can act on files that are no longer where it believes, and remove the wrong one.

A copy also takes long and passes through many states, so a job resumed after tfx exits cannot easily be known to be right.

## Decision

- A step ends in success, failure, or an unknown outcome. The outcome is unknown when the step returns an error that does not tell whether it took effect (the list is in [write.go](../../internal/fs/write.go)) and any volume the job touches is a network one ([ADR-004](004-the-volume-of-a-path-comes-from-the-mount-table.md)): the destination, the parent of a new directory, the source of a move or a delete. On a local disk, the same error is a failure.
- After an unknown outcome of any step, the job stops as unsure. It cleans nothing up, undoes no swap, and is not tried again; it says what is where.
- The one exception is removing an overwritten destination once it matched what the user saw: when that fails, or its outcome is not known, the job says the name the file may still be under and goes on, since only that file is affected and it was meant to go.
- A job the user stops ends at the next step boundary and removes its temporary file; a commit already started is waited for. A file written to its temporary name and not yet committed is removed. A stopped job is not tried again.
- Retrying a failed job runs only its failed steps, and decides each again from the files as they are now.
- Jobs are not resumed at the next start. Temporary and set-aside names (`.tfx-tmp-`, `.tfx-old-`) left by another run are marked in the listing as left by tfx, and the user decides what to do with them. They are shown whether the hidden files are shown or not, although their names start with a dot: a set-aside file may hold the only copy of what an overwrite stopped halfway was replacing, and the user cannot decide about a file not seen. The temporary files the running tfx is writing are hidden.
- Quitting while jobs run asks first. On quit, tfx waits a bounded time for jobs to stop and remove their temporary files.

[jobs_test.go](../../internal/engine/jobs_test.go) holds these rules, including a swap whose outcome is not known, which removes nothing. [order_test.go](../../internal/tui/order_test.go) holds that the names left by another run are shown with the hidden files hidden.

## Alternatives

- Treating every error as a failure that can be retried. A step that took effect would be made again and could act on another file.
- Resuming jobs at the next start. Being sure that a half-done copy is resumed right costs more than the user starting it again.

## Consequences

- After an unknown outcome the user sorts out the files, guided by what the job reported.
- An empty file or directory left at a real name by [ADR-009](009-without-an-exclusive-rename-a-held-name-narrows-the-window.md)'s way cannot be told from the user's own, and is not marked.
