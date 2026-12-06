# ADR-020: The parent row is not an entry

## Status

Accepted

## Context

A pane lists the entries of its directory. Going up was a key alone, so the mouse could not leave a directory, and nothing in the list showed the way up. Most two-pane file managers put a `..` row at the top of the list for both.

A row named `..` joined to the pane's directory is the parent directory itself. Every operation that takes the file under the cursor (trash, delete for good, move, rename, an action given `{path}`) would act on the whole parent directory if it forgot to leave that row out, and each new operation would have to remember it again.

## Decision

- Each pane shows a parent row at the top of its list wherever going up goes somewhere: not at the root, and at the top of a zip it goes back to the zip's directory ([ADR-015](015-a-zip-is-a-read-only-directory-with-its-names-made-safe.md)). Opening it goes up, as the key does.
- The parent row is not an entry. It is not among the rows read from the directory, and while the cursor is on it there is no row under the cursor. An operation that forgets about it finds nothing to act on, so the parent row never becomes the path of a file operation.
- Operations that do not take the row under the cursor keep working on the parent row: making a directory in the directory shown, retrying a job, and actions that do not use the file under the cursor. None of them acts on the parent directory.
- Where a row of the list is drawn, and which row the cursor is on, are kept apart, and every move between the two goes through one pair of conversions in [tab.go](../../internal/tui/tab.go). A shift between them would make an operation act on the file next to the one drawn as the cursor's.
- In a tree, the row that stands under a directory while it is read is not an entry either, for the same reason: its directory joined to an empty name is the directory itself. While the cursor is on it there is no row under the cursor, and the indent and the click on a directory's mark go through the same pair of conversions.
- Entering a directory puts the cursor on its first entry, or on the parent row when there is none. While the directory is read, keys do not move the cursor, so that keys typed ahead act on what comes; only a click can choose the parent row then. A cursor the user has not moved is never moved by a listing that arrives ([ADR-002](002-only-the-latest-read-of-a-pane-is-shown.md)).

[parent_test.go](../../internal/tui/parent_test.go) holds these rules: every key of the pane, and actions given the file under the cursor, are sent with the cursor on the parent row, and no job or command gets the parent directory or the pane's own; and the row drawn as the cursor's is the row acted on after every way of moving it. [tree_test.go](../../internal/tui/tree_test.go) does the same with the cursor on the row of a directory being read.

## Alternatives

- A row named `..` among the entries. Drawing, scrolling and the mouse would work as they are, but an operation that forgot to leave it out would act on the parent directory.
- The engine listing `..` as an entry. Jobs, polls, marks and the search read the listing too, and each would have to know it.
- Putting the cursor on the parent row while a directory is read, and moving it to the first entry when the listing comes. Enter would go up or go in depending on how fast the listing came.

## Consequences

- Code that draws, scrolls or hit-tests the list works in drawn lines and converts through the pair in tab.go; using a row index as a line, or the reverse, breaks the guarantee the test checks.
- An operation that does not take the row under the cursor has to decide for itself what it does on the parent row.
