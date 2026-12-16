# tfx

A two-pane file manager for the terminal. Copy and move between two panes with one key, on local disks and on mounted volumes such as SMB shares.

![tfx copying two files between the panes, with a preview of a picture and a second tab](docs/demo.gif)

tfx takes after [あふｗ](https://afxw.sakura.ne.jp/) (AFXW), a two-pane file manager for Windows that does each operation with one key. Most terminal file managers are built around one pane; tfx keeps the two panes side by side, so moving files back and forth between two directories is what it does best. The name says both: Terminal File eXplorer, and a terminal AFX.

tfx runs on macOS and Linux.

## Features

- Two panes, moved in and between with the keys or the mouse. The border between them can be dragged, and where it was is kept for the next run
- Up to nine tabs in each pane, each a directory with its own cursor and marks
- Copy, move, trash, delete, rename and make a directory, run as jobs you can list and stop
- A copy never replaces a file you did not choose to replace. When a name is taken, you choose to overwrite, skip or keep both
- Local disks and mounted volumes such as SMB shares, read without stopping the screen
- `L` lists the volumes mounted with their free space, and the places you keep, to go to
- A preview and a viewer: text highlighted, binary as hex, and images drawn in the terminal (with the kitty graphics protocol where the terminal has it, and half blocks elsewhere)
- Search as you type, with romaji finding Japanese names through migemo
- `f` finds everything below a directory with fd, narrowed as you type, and goes to what you choose
- Zip files opened as read-only directories, and extracted
- Your own commands in the config file, and your editor and the default app on the files
- On macOS, `p` shows the file under the cursor, or the files marked, in Quick Look
- `?` lists the keys, and `ctrl+p` runs any action by its name

## Install

With Homebrew:

```sh
brew install babarot/tap/tfx
```

With Nix, from [babarot/nur-packages](https://github.com/babarot/nur-packages):

```sh
nix run github:babarot/nur-packages#tfx
```

Or download a binary for macOS or Linux (amd64 or arm64) from the [releases](https://github.com/babarot/tfx/releases). Or build it with Go 1.26.6 or later:

```sh
go install github.com/babarot/tfx@latest
```

## Verifying a release

Each archive of a release, and its checksums file, comes with a [build provenance attestation](https://docs.github.com/en/actions/security-for-github-actions/using-artifact-attestations/using-artifact-attestations-to-establish-provenance-for-builds) made by the release workflow. Check that an archive you downloaded was built by that workflow from this repository with the [GitHub CLI](https://cli.github.com/manual/gh_attestation_verify):

```sh
gh attestation verify tfx_Linux_x86_64.tar.gz \
  --repo babarot/tfx \
  --signer-workflow babarot/tfx/.github/workflows/release.yaml \
  --source-ref refs/heads/main
```

A checksum taken from the same release only shows that the download matches that release; the attestation also shows that the archive was built by this repository's release workflow, not uploaded from somewhere else. Releases before the first one with attestations have none.

## Usage

```sh
tfx            # both panes in the current directory
tfx ~/Downloads
```

The keys are those of a pane unless a popup is open. These are the ones used most:

| Key | Does |
|---|---|
| `j` `k`, `enter` `l`, `backspace` `h` | move, open, go to the parent |
| `T` | show the tab as a tree: there `l` opens a directory in place, `h` folds it, `enter` makes it the tab's |
| `tab` | switch to the other pane |
| `space` | mark |
| `c` / `m` | copy / move the marked files, or the one under the cursor, to the other pane |
| `d` / `D` | send to the trash / delete for good (`D` asks first) |
| `r` / `K` | rename / make a directory |
| `/` `n` | search, next match |
| `f` | find everything below the directory with [fd](https://github.com/sharkdp/fd), narrowed as you type, and go to what you choose |
| `v` | preview |
| `/` `n` `N` `w` `#` `:` `e` | in the viewer (`enter` on a file): search, next and previous match, wrap lines, line numbers, go to a line, open the editor at the line shown |
| `t` `x` `[` `]` `1`–`9` | new tab, close tab, previous and next tab, tab by number |
| `L` / `J` | volumes and places / jobs |
| `e` / `O` / `Y` | editor / default app / copy the path |
| `p` | show in Quick Look (macOS) |
| `U` | extract a zip |
| `q` | quit |

`?` lists every key, and every key can be changed under `[keys]` in the config file.

A delete for good and an overwrite take a key, never a click alone, since neither can be undone.

## Configuration

tfx reads `~/.config/tfx/config.toml`, and writes an empty one on the first run: a setting left out takes its default. A mistake in it stops tfx with its line and column. `tfx config reference` prints every setting; [docs/reference/configuration.md](docs/reference/configuration.md) describes them.

Three settings are worth making first:

```toml
[trash]
# tfx sends files to the trash with a command of your choice; with none, d does nothing
command = ["gomi", "{paths}"]

[rename]
# with files marked, r hands them to a bulk renamer (naminator, vidir, mmv...); with none, r refuses them
bulk_command = ["naminator", "{paths}"]

[search]
# C/Migemo's dictionary, to find Japanese names by romaji
migemo_dict = "/opt/homebrew/share/migemo/utf-8/migemo-dict"
```

Commands of your own go under `[[actions]]`, run by a key or from `ctrl+p` on the marked files:

```toml
[[actions]]
key = "z"
name = "zip the marked files"
run = ["zip", "-r", "archive.zip", "{paths}"]
confirm = true
```

What tfx remembers between runs (where the screen was split, and your places) is kept in `~/.local/state/tfx`, apart from the config file. The log is there too, under `logs/`.

## Development

The tasks are in `mise.toml`: `mise run build`, `mise run test`, `mise run lint`, `mise run vuln`. The layers of the code are in [docs/architecture.md](docs/architecture.md), and the decisions that shape it in [docs/adr](docs/adr).

The recording above is made with [VHS](https://github.com/charmbracelet/vhs): `vhs demo/demo.tape` runs tfx from `demo/` on a made-up home directory, written to a temporary directory with fixed contents and times and removed on quit, and writes `docs/demo.gif`.

## License

[MIT](LICENSE)
