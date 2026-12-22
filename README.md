<p align="center">
    <img src="docs/dragoon.png" alt="Dragoon" width="600">
</p>

# Dragoon

Jump to directories you've visited in Fish, Bash or Zsh. Dragoon learns from `cd`, ranks matches by frequency and recency, and ships its own interactive picker in one Go binary. It runs without fzf or zoxide.

## Install

### Homebrew

Install Dragoon from [tombell/formulae](https://github.com/tombell/homebrew-formulae), then [set up your shell](#set-up-your-shell).

```sh
brew install tombell/formulae/dragoon
```

If Homebrew reports an untrusted tap, run `brew trust --formula tombell/formulae/dragoon` to trust just this formula, then retry the install.

### Release binary

Download the archive for your machine and its matching `.sha256` file from [GitHub Releases](https://github.com/tombell/dragoon/releases). Both are public and available without a GitHub account.

| Platform | ARM64                          | AMD64                  |
| -------- | ------------------------------ | ---------------------- |
| macOS    | `darwin-arm64` (Apple silicon) | `darwin-amd64` (Intel) |
| Linux    | `linux-arm64` (aarch64)        | `linux-amd64` (x86_64) |

To download, verify and install `v0.1.1` on Apple silicon, run these commands in an empty directory. Replace `darwin-arm64` throughout for other platforms.

```sh
curl -fLO https://github.com/tombell/dragoon/releases/download/v0.1.1/dragoon-v0.1.1-darwin-arm64.tar.gz &&
  curl -fLO https://github.com/tombell/dragoon/releases/download/v0.1.1/dragoon-v0.1.1-darwin-arm64.tar.gz.sha256 &&
  shasum -a 256 -c dragoon-v0.1.1-darwin-arm64.tar.gz.sha256 &&
  tar -xzf dragoon-v0.1.1-darwin-arm64.tar.gz dragoon &&
  mkdir -p "$HOME/.local/bin" &&
  install -m 755 dragoon "$HOME/.local/bin/dragoon"
```

Ensure `~/.local/bin` is on PATH. In Fish, run `fish_add_path ~/.local/bin`. Check the installed binary with `dragoon --version`.

### From source

With Go 1.26 or newer, run `go install ./cmd/dragoon` from the repository root and make sure your Go binary directory is on PATH. Local development builds report `dragoon dev`.

## Set up your shell

To bring over your existing zoxide history, [import it](#history) before enabling automatic tracking. Run the line for your shell to try Dragoon now. Add it to the listed file for new interactive sessions.

| Shell     | Startup file                                                   | Initialization                |
| --------- | -------------------------------------------------------------- | ----------------------------- |
| Fish 4    | `~/.config/fish/config.fish` inside `if status is-interactive` | `dragoon init fish \| source` |
| Bash 4.4+ | `~/.bashrc`                                                    | `eval "$(dragoon init bash)"` |
| Zsh       | `~/.zshrc`                                                     | `eval "$(dragoon init zsh)"`  |

For Zsh completion, place the line after `compinit`. If your configuration doesn't already run it, add `autoload -Uz compinit && compinit` first.

Fish and Zsh record visits when the directory changes. Bash checks for changes before each prompt, so a line with several `cd` commands records only the final directory. All three shells share the same history.

Dragoon skips shortcuts already taken by commands, functions, aliases or Fish abbreviations. To keep zoxide's `z` and `zi`, add `--cmd d` to the init command, for example `eval "$(dragoon init bash --cmd d)"`. Both tools can record visits while loaded. To remove the integration, delete the initialization line and open a new shell.

## Jump to a directory

Visit a few directories with `cd`, then try these commands.

| Command      | Also works as              | What it does                               |
| ------------ | -------------------------- | ------------------------------------------ |
| `d api`      | `z api`, `dragoon api`     | Jump to the best match for `api`           |
| `d work api` | `z work api`               | Match `work` followed by `api` in the path |
| `di`         | `zi`, `dragoon -i`         | Pick from recorded directories             |
| `di api`     | `zi api`, `dragoon -i api` | Start the picker with matching directories |
| `d -`        | `z -`, `dragoon -`         | Go back                                    |
| `d`          | `z`, `dragoon`             | Go home                                    |

An existing directory takes priority over history. Use `d -- ./edit` to force a literal path. Searches ignore case and match words in order. The final word must reach the last path component, so `d api` matches `work/api` and skips `work/api/tests`.

Type `d api` followed by **Space** and **Tab** to pick a match. Type more words to filter, use the arrow keys or Tab and Shift-Tab to move, and press Enter to select. Fish jumps immediately. Bash and Zsh insert the selected path into the command line, so press Enter again to jump. Ctrl-U clears the filter. Escape or Ctrl-C cancels.

While the picker shows **loading…**, you can filter, select or cancel. Dragoon adds available directories in rank order and keeps your selection in place.

The shell integration changes the current directory. In scripts, `dragoon query api` prints a path. Use `dragoon query -ls` to list paths with scores and `dragoon --help` for all flags.

## History

Dragoon keeps its own history in `$XDG_DATA_HOME/dragoon/history.db`, defaulting to `~/.local/share/dragoon/history.db`. Fish private sessions skip automatic recording.

- `dragoon add PATH` records a visit. `dragoon remove PATH` forgets the directory.
- `dragoon edit` opens the history editor. Ctrl-W raises the rank, Ctrl-S lowers it, Ctrl-D removes an entry, and Ctrl-R reloads. Changes save immediately. Escape closes the editor. Removing an entry leaves the directory on disk.
- `dragoon import zoxide /path/to/db.txt` reads a zoxide 0.11 text database into empty Dragoon history. Run it before recording visits if you want to migrate. The source file stays unchanged.
- `dragoon export` prints history in the same format, including missing directories. Redirect it to a file to back up history or import it into another build.

| Environment variable       | Effect                                                                                                             |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `DRAGOON_DATA_DIR`         | Set the absolute directory for the history file                                                                    |
| `DRAGOON_EXCLUDE_DIRS`     | Replace the default home exclusion with colon-separated path patterns. Each `*` matches within one path component. |
| `DRAGOON_RESOLVE_SYMLINKS` | Set to `1` to record physical paths                                                                                |

## Development

```sh
go test ./...
go test -race ./...
go vet ./...
```

The integration tests use temporary homes and pseudoterminals. Tests for each shell skip when that shell is unavailable.

See [performance benchmarks](docs/benchmarks.md) for the baseline, reproduction commands and comparisons with the Rust, Zig and [Blood](https://github.com/anomalyco/blood) ports in `rust/`, `zig/` and `blood/`. The [release instructions](docs/releasing.md) cover packaging and publishing.

The name comes from the Dragoon job in Final Fantasy and its Jump ability.
