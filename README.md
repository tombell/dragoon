<p align="center">
    <img src="docs/dragoon.png" alt="Dragoon" width="600">
</p>

# Dragoon

Jump to directories you've visited in Fish. Dragoon learns from `cd`, ranks matches by frequency and recency, and ships its own interactive picker in one Go binary. It runs without fzf or zoxide.

## Try it in Fish

With Go 1.26 or newer and Fish 4, run these commands from the repository root.

```fish
go build -o bin/dragoon ./cmd/dragoon
set -gx PATH "$PWD/bin" $PATH
dragoon init fish | source
```

Visit a few directories with `cd`, then try these commands.

| Command | Also works as | What it does |
| --- | --- | --- |
| `d api` | `z api`, `dragoon api` | Jump to the best match for `api` |
| `d work api` | `z work api` | Match `work` followed by `api` in the path |
| `di` | `zi`, `dragoon -i` | Pick from recorded directories |
| `di api` | `zi api`, `dragoon -i api` | Start the picker with matching directories |
| `d -` | `z -`, `dragoon -` | Go back |
| `d` | `z`, `dragoon` | Go home |

An existing directory takes priority over history. Use `d -- ./edit` to force a literal path. Searches ignore case and match words in order. The final word must reach the last path component, so `d api` matches `work/api` and skips `work/api/tests`.

Type `d api` followed by **Space** and **Tab** to pick a match. Type more words to filter, use the arrow keys or Tab and Shift-Tab to move, and press Enter to jump. Ctrl-U clears the filter. Escape or Ctrl-C cancels.

## Set up Fish

Run `go install ./cmd/dragoon` and ensure your Go binary directory is on PATH. Add the following to `~/.config/fish/config.fish` for new sessions.

```fish
if status is-interactive
    dragoon init fish | source
end
```

Dragoon skips shortcuts already taken by another command, function or abbreviation. To keep zoxide's `z` and `zi`, use `dragoon init fish --cmd d | source` instead. Both tools can record visits while loaded. To switch fully, replace the zoxide initialization line with Dragoon's and open a new shell.

The Fish integration performs the actual directory change. In scripts, `dragoon query api` prints a path. Use `dragoon query -ls` to list paths with scores and `dragoon --help` for all flags.

## History

Dragoon keeps its own history in `$XDG_DATA_HOME/dragoon/history.db`, defaulting to `~/.local/share/dragoon/history.db`. Fish private sessions skip automatic recording.

- `dragoon add PATH` records a visit. `dragoon remove PATH` forgets the directory.
- `dragoon edit` opens the history editor. Ctrl-W raises the rank, Ctrl-S lowers it, Ctrl-D removes an entry, and Ctrl-R reloads. Changes save immediately. Escape closes the editor. Removing an entry leaves the directory on disk.
- `dragoon import zoxide /path/to/db.txt` reads a zoxide 0.11 text database into empty Dragoon history. Run it before recording visits if you want to migrate. The source file stays unchanged.

| Environment variable | Effect |
| --- | --- |
| `DRAGOON_DATA_DIR` | Set the absolute directory for the history file |
| `DRAGOON_EXCLUDE_DIRS` | Replace the default home exclusion with colon-separated path patterns. Each `*` matches within one path component. |
| `DRAGOON_RESOLVE_SYMLINKS` | Set to `1` to record physical paths |

## Development

```sh
go test ./...
go test -race ./...
go vet ./...
```

The Fish integration tests use temporary homes and a pseudoterminal. They skip when Fish is unavailable. See [the project plan](PLAN.md) for the roadmap, including Bash and Zsh support.

The name comes from the Dragoon job in Final Fantasy and its Jump ability.
