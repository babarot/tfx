# ADR-002: Only the latest read of a pane is shown

## Status

Accepted

## Context

Reads run away from the screen ([ADR-001](001-only-the-engine-touches-the-disk.md)), so they finish in any order. A user opens a directory and leaves it before it is read; a job changes a directory while it is being read; a preview is asked for one file after another as the cursor moves. A result drawn after a newer one puts back a state that is no longer true.

A read on a share that stops answering can be canceled, but the call it made may not return. Waiting for it keeps the user in a pane they cannot leave.

A listing that changes under the cursor moves rows. A cursor kept on a row number then stands on another file, and the next key acts on that file.

## Decision

- Every read of a directory gets a generation. Its result is shown only while its generation is still the latest for that view.
- Opening another directory in a pane does not wait for the read that is running. The old read is left to finish on its own, the new one starts at once, and the old result is dropped by its generation.
- A read that started while a job was changing the directory is made again after the job ends, so that the state before the job is not drawn back.
- The preview and the viewer follow the same rule: only the result of their latest read is shown.
- The cursor is tied to the name of a file on disk, not to a row. When a read adds or removes rows, it stays on the same file. When that file goes away from outside, its row stays as it was last seen, marked as gone, with the cursor on it, until the cursor leaves; an operation on a gone row is refused with the reason.
- Until the user moves the cursor with a key or the mouse, it stays on its row, so that a listing filled in after its names does not move it.
- Where a tab orders its rows by size or by time, the cursor follows the name of its file from the first listing on, moved or not. A listing filled in after its names, sent with no size or time, then moves rows, and so does a poll that sees a size or a time change; a cursor kept on its row would stand on another file while operations are allowed. In an order by name or by extension, which a listing filled in does not change, the rule above holds.

[engine_test.go](../../internal/engine/engine_test.go) holds the rules for directories, and [tui_test.go](../../internal/tui/tui_test.go) those for the cursor.

## Alternatives

- Waiting for the old read to be canceled before starting the new one. A call into a share that does not answer never returns, and the pane would never leave it.
- Moving the cursor to the next row, and saying so, when its file goes away. A user who presses the next key before reading the message deletes or moves another file.

## Consequences

- A read left to finish still holds its place among the reads that may run at once until its call returns; [ADR-003](003-reads-are-limited-per-network-mount.md) keeps that to its own mount.
- Every new kind of read has to carry a generation, or it can draw a stale result.
