# ADR-024: The finder runs fd outside the read limits

## Status

Accepted

## Context

A pane reads one directory. Finding a file somewhere below it means listing every directory under it, which on a large tree is many thousands of reads. fd does it well: it walks in parallel, follows `.gitignore`, and streams what it finds as it goes. Walking the tree in tfx would mean writing a second fd, and walking it through the engine's reads would hold the places of every pane on the volume for as long as the walk takes.

[ADR-003](003-reads-are-limited-per-network-mount.md) limits the reads of directories that panes show, per network mount, so that a slow share does not take every place. fd runs in a process of its own and walks with threads of its own: the engine cannot hold it to those limits. On a share, a walk is many calls to the server, and it can take long.

[ADR-001](001-only-the-engine-touches-the-disk.md) keeps every read of the disk in the engine, and every program run in [internal/command](../../internal/command); [ADR-014](014-commands-run-without-a-shell.md) runs them without a shell and stops a program in the background with what it started.

## Decision

- The finder lists what is under the directory of the active tab with fd. tfx names fd and makes its command; the user may only add options to it (`[finder] args`), and only those of a fixed list that change which entries fd lists: never what it prints, its pattern, the paths it walks, or whether the hidden files are listed, which follows the tab. The list says what is allowed, long options only with any value after `=`, and everything else is refused ([settings.go](../../internal/config/settings.go)): a list of what is refused let through short options that carry another (`-Hx` runs a command on every entry), aliases, and options that take the next argument. tfx reads fd's output as NUL-separated paths under the directory, a directory's ending in a slash, and takes an entry's kind from that slash alone: the screen never asks the disk what an entry is.
- The listing is the engine's. The engine is given a function that runs fd, as it is given the trash ([ADR-010](010-the-trash-is-a-command-the-user-names.md)), and sends what fd prints to the screen in batches as events. Each find has a generation; the screen drops an event of any find but the one its finder started.
- One find runs at a time. Closing the finder, opening it again, or opening it on another directory stops the find before it, and fd is stopped with everything it started. tfx quitting stops it too. A find stops by itself past a fixed number of entries, a constant, and says so.
- On a network volume the finder runs all the same, outside the limits of [ADR-003](003-reads-are-limited-per-network-mount.md): it runs only when the user starts it, the status line says that fd walks the share, and closing the finder stops it.
- Without fd, the finder is refused with the reason. Inside a zip it is refused, as fd cannot read one.

[find_test.go](../../internal/engine/find_test.go) holds the batches, the generations and the stopping; [command_test.go](../../internal/command/command_test.go) the stream and the stopping of a group; [finder_test.go](../../internal/tui/finder_test.go) the screen's side, the refusals among it.

## Alternatives

- A walker of tfx's own, through the engine's reads. It would hold the places of the panes on the volume for the length of the walk, and repeat what fd does well, `.gitignore` included.
- A walker of tfx's own when fd is not installed. Two ways of listing would differ in what they list and in what they ignore, and the second would carry the cost above. Refusing says what to install.
- Refusing the options known to change fd's output, and taking the rest. Short options combine, options have aliases, and fd adds options: the check could never be sure to have them all.
- Letting the user replace the command. tfx could then rely neither on `--hidden` following the tab nor on the shape of the output it reads.
- Refusing the finder on a network volume. A share is where a file is hardest to find by walking panes, and the user, who started the walk, can stop it.

## Consequences

- A walk on a share loads the server outside any limit tfx keeps, while it runs; a pane on the same share may be slower for it.
- The kind of an entry is only what fd's slash says: a fd that marks no directory shows every entry as a file, and choosing a directory then shows it in its parent instead of entering it.
- An option of fd that a user wants is refused until it is added to the list, after checking against fd that it changes only which entries are listed.

## Not decided here

- Finding from somewhere other than the active tab's directory, such as the home directory.
