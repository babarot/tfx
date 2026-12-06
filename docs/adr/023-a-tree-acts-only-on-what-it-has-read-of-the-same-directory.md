# ADR-023: A tree acts only on what it has read of the same directory

## Status

Accepted

## Context

A tab can show its directory as a tree, with directories opened in place under their rows. Each open directory is a read of its own, by its path, and the rows under it are joined to that path when an operation takes them. Several things can make those rows stand for files they are not:

- A directory open by its path is not told when another directory takes its place: removed and made again, or renamed away and replaced. Its rows would then name files of the new directory that happen to have the same names.
- A tab that is hidden stops reading. Shown again, it shows what it had, and a tree has many directories to read again, not one.
- A job changes the directories it writes to, and in a tree a directory open under a destination changes too when a directory is copied onto it whole.
- Marks in a tree are in several directories, so two marked files can have the same name, and a marked directory can hold another marked file. A copy or a move puts every source in one destination.
- A popup that asks before it acts stays open while listings come, and a command given a file's name runs in some directory: both can name a file other than the one chosen.
- The rows of a list were marked by their names, which a tree cannot do.

## Decision

- Each directory open in a tree is read through a view of the engine of its own, with its own generations, watching or polling and limits on reads ([ADR-002](002-only-the-latest-read-of-a-pane-is-shown.md), [ADR-003](003-reads-are-limited-per-network-mount.md), [ADR-018](018-names-come-first-only-where-each-entry-costs-a-call.md)). Folding it forgets the view, and so do going to another directory, back to a list, hiding the tab and quitting. A tab keeps at most a fixed number of directories open, fewer on a network volume, and refuses to open more with the reason. The numbers are constants: what a volume bears does not differ by person.
- When the listing of a directory no longer has the row of a directory open under it, or has it as another kind or with another inode, that directory is folded with every directory open under it, and the marks in them are taken away. Inodes are compared only where both are known: names sent first and the rows of a zip have none, and a tree folded at every such listing could not be used.
- A popup that will act on files (a question before a delete or an action, a rename, making a directory) holds the directories they are in as the tab showed them when it opened. When one of them is folded before the popup is answered, for any reason, the popup is closed with the reason: accepted, it would act on paths that may name files of the directory that took its place.
- A directory open in the tree is folded, with the marks in it, before tfx renames it. Its rows are not carried over to the new path.
- Shown again, a tab reads again its directory and every directory open in its tree, and refuses every operation until each has come whole. A directory that cannot be read, or is gone, is folded with the marks in it.
- Marks are kept by full path, in a list as in a tree, and a mark that is not on a row shown goes: hidden, gone, or in a directory folded. What is not shown is not acted on.
- A copy or a move is refused, before it starts, when a directory and something in it are both among its sources, or two of them have names a volume may take for one, the same but for case or Unicode form: it would handle a file twice, or put two files in one place, where a move told to overwrite would lose the first.
- A command tfx runs on files (an action of the config file, the editor, the default app) runs in the directory they are in, which is what its directory placeholder becomes, so that a name given to it is the name of the file acted on. Files in several directories run in the tab's directory, and a command that takes a single name is refused for them. [actions.go](../../internal/tui/actions.go) decides it.
- The destination of a copy or a move is the directory of the other tab, even when that tab shows a tree: where files go does not hang on where its cursor is.
- A zip is entered only as the directory of a tab, never opened in place in a tree: what is refused inside a zip is decided by the tab's directory ([ADR-015](015-a-zip-is-a-read-only-directory-with-its-names-made-safe.md)).
- A job holds, and reads again when it ends, the views of the directories it changes and of every directory under them ([ADR-002](002-only-the-latest-read-of-a-pane-is-shown.md)), so that a listing read while it ran is not drawn after it.

[tree_test.go](../../internal/tui/tree_test.go) holds the rules of the screen, [policy_test.go](../../internal/policy/policy_test.go) the refusals, and [engine_test.go](../../internal/engine/engine_test.go) and [replace_test.go](../../internal/engine/replace_test.go) the holds and the reads after a job.

## Alternatives

- Keeping a directory open while its row is replaced, and reading it again. The rows read before the next listing would still be taken as the new directory's files, and a mark on one would act on a file the user never saw.
- Following a renamed directory by rewriting the paths under it. The views, their generations and the marks would all have to change together, and a mistake would act on another file.
- Allowing operations once the tab's own directory has come back after it was shown again. The rows and marks of the directories open under it would still be those of before, and a copy, a move or a delete could act on them.
- Copying into the directory of the row under the other tab's cursor. Moving that cursor would change where a copy writes.
- Opening a zip in place in a tree. The refusals that keep a zip read only would not see it, since they look at the tab's directory.

## Consequences

- Every new operation that takes rows takes their full paths, never the tab's directory joined to a name, and every new popup that acts on files holds their directories.
- Code that changes which rows are shown has to drop the marks no longer shown and fold the directories whose rows went.
- A tree costs a read, and a watch or a poll, for each directory open, which the cap keeps bounded.
