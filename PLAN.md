# Dragoon

A directory jumper written from scratch in Go. The name comes from the Dragoon job in Final Fantasy and its signature Jump ability.

Ship one executable, `dragoon`. Write the Go code, shell integrations and picker from scratch. Use zoxide 0.11.0 as a behavioral reference only. The build, tests and installed program must work without zoxide or fzf.

Target macOS and Linux. Fish is the primary shell for development, examples and release tests. Add Zsh and Bash after the Fish workflow works end to end.

## Commands

| In an initialized shell | Shortcuts | Behavior |
| --- | --- | --- |
| `dragoon work api` | `d work api`, `z work api` | Jump to the highest-ranked matching directory |
| `dragoon -i api` | `di api`, `zi api` | Open the built-in picker |
| `dragoon` | `d`, `z` | Go home |
| `dragoon -` | `d -`, `z -` | Return to the previous directory |
| `dragoon query api` | | Print a matching path for scripts |
| `dragoon edit` | | Manage directory history |

Use `d` and `di` in examples. Provide `z` and `zi` by default for people coming from zoxide. All four shortcuts share the same history and jump logic.

## First demo in Fish

For everyday use, put `dragoon init fish | source` inside the interactive block of `~/.config/fish/config.fish`. To try Dragoon alongside zoxide, use `dragoon init fish --cmd d | source` to enable only the `d` and `di` shortcuts. Both tracking hooks will record visits while both tools are loaded. For a full switch, replace the zoxide initialization line with the default Dragoon line and start a fresh Fish session.

For the demo, put the built binary on PATH and start an interactive Fish session with a temporary home, empty Fish configuration and isolated data directory.

```fish
dragoon init fish | source
mkdir -p "$HOME/work/api" "$HOME/play/api"
cd "$HOME/work/api"
cd "$HOME/play/api"
cd "$HOME/work/api"
cd "$HOME"
d api                   # lands in work/api
di api                  # type play and press Enter to reach play/api
zi api                  # press Escape to stay in play/api
z work api              # returns to work/api
```

This exercises automatic tracking, ranking, selection and cancellation. The shell hook records visits after successful directory changes. Querying or highlighting a candidate never increments its rank.

## Architecture

| Package | Responsibility |
| --- | --- |
| `cmd/dragoon` | Dispatch subcommands, handle streams and map errors to exit codes. Keep cleanup inside a returning function before calling `os.Exit`. |
| `internal/store` | Own the on-disk schema, visit updates, aging, deletes, snapshots and optional import. |
| `internal/search` | Match paths, score entries and order results. Accept a fixed time for deterministic tests. |
| `internal/shell` | Embed original shell templates with `go:embed` and generate functions, hooks and completions. |
| `internal/picker` | Model filtering, scrolling and selection independently from rendering. Share the UI between query and edit modes. |

Use the standard library for CLI parsing and templates. Use [bbolt](https://pkg.go.dev/go.etcd.io/bbolt) for transactional storage and [tcell](https://pkg.go.dev/github.com/gdamore/tcell/v2) for terminal input and rendering. Both are proposed Go module dependencies. There is no daemon, external selector or process to run in the background.

## Build sequence

### 1. Persist visits and answer queries

Implement `add`, `remove` and `query` first. Support `--list/-l`, `--score/-s`, `--all/-a`, `--exclude`, `--base-dir` and `--` before positional arguments.

- Store a versioned database at `$XDG_DATA_HOME/dragoon/history.db`, falling back to `~/.local/share/dragoon/history.db`. Allow an absolute `DRAGOON_DATA_DIR` override. Create the directory and file with modes 0700 and 0600. Never discover or update zoxide's database automatically.
- Key entries by absolute path. Store a floating-point rank and last visit time in Unix seconds. Start at rank 1, increment on each visit and refresh the timestamp. Preserve logical paths by default, offer symlink resolution, and exclude home by default with configurable exclusion globs. Reject line breaks in stored paths because the shell protocol is line-oriented.
- Update the entry and total rank in one transaction. Follow [zoxide's aging rule](https://github.com/ajeetdsouza/zoxide/blob/v0.11.0/src/db/mod.rs#L191-L205) when total rank exceeds 10,000. Multiply ranks by `9000 / total`, remove values below 1 and recompute the total. Keep the total consistent on edits and removals too.
- Set a bounded database open timeout. Copy entries out of the read transaction and close the **database handle** before filesystem checks or interactive input. bbolt holds a file lock while the handle is open. A picker left open in one shell must allow another shell to record visits.
- Apply [ordered keyword matching](https://github.com/ajeetdsouza/zoxide/blob/v0.11.0/src/db/stream.rs#L78-L102) case-insensitively, without overlapping terms. The text after the last match must contain no slash. Thus `work api` matches `/work/api` and skips `/work/api/tests`. A trailing slash in `work/` matches direct children of `work`.
- Calculate [frequency and recency scores](https://github.com/ajeetdsouza/zoxide/blob/v0.11.0/src/db/dir.rs#L18-L30) from a single clock reading. Multiply rank by 4 for ages under one hour, 2 under one day, 0.5 under one week and 0.25 thereafter. Break ties by most recent visit, then path for deterministic results.
- Filter by directory boundaries for `--base-dir` and by exact path for `--exclude`. Check existence in descending score order and stop at the first usable result for a normal query. Skip unavailable paths unless `--all` is set. Retain temporarily missing mounts in history.

**Acceptance test** — With a fixed clock, verify scores at each boundary, aging, ordering, slash queries, excluded paths and missing directories. Concurrent processes adding visits to the same directory must preserve every successful increment. An empty list succeeds with no output. A failed single-result lookup exits 1.

### 2. Make everyday jumps work in Fish

Generate `dragoon init fish` output from an embedded Fish template. Define a Fish function named `dragoon` so jumps can change the calling shell's directory. Forward `init`, `add`, `remove`, `query`, `edit`, `import`, help and version flags to `command dragoon` to bypass the function. Use `dragoon -- ./edit` to visit a directory named after a subcommand.

Route `d` and `z` directly to one jump helper and `di` and `zi` to one picker helper. Treat `d edit` as a directory search. The default prefixes are `d` and `z`. An explicit `--cmd NAME` selects just `NAME` and `NAMEi`. Validate the prefix, skip shortcuts already owned by other functions, commands or abbreviations, and leave their completions alone. Re-sourcing must remain safe.

Register one named [Fish event handler](https://fishshell.com/docs/current/cmds/function.html) with `--on-variable PWD`. In a normal session, call `command dragoon add -- "$PWD"` quietly. Skip automatic recording when `$fish_private_mode` is nonempty. Re-sourcing must replace the handler without accumulating listeners. Leave visit recording entirely to this hook.

Use Fish's `cd` function to preserve directory history, including `d -`. Handle home, existing directories and explicit `d -- path` directly. Otherwise capture `set -l dest (command dragoon query --exclude "$PWD" -- $argv)`. Propagate query failure or cancellation and call `cd -- "$dest"` only for one nonempty result. Never evaluate returned paths as code.

**Acceptance test** — Syntax-check generated output with `fish --no-execute`. Run the demo through `d api` in normal Fish with isolated configuration. On the local Fish 4.9.3 installation, `fish --no-config` enables private mode and skips tracking. Test private sessions separately. Source twice and verify one visit per directory change, zero on failure and zero in private mode. Cover `d -`, spaces, quotes, leading dashes, Unicode and shell metacharacters. Test equivalent jumps via `dragoon`, `d` and `z`, management command forwarding, and startup with existing zoxide functions. Verify that `--cmd d` leaves `z` and `zi` untouched.

### 3. Build the native picker

Implement `query --interactive/-i` and wire it to `dragoon -i`, `di` and `zi` with `command dragoon query --interactive -- $argv`. Start with three static rows under a pseudoterminal, then connect the ranked query results.

- Open the controlling terminal with tcell's `NewDevTty` and `NewTerminfoScreenFromTty`. Keep rendering and keys separate from stdout, including when the shell captures stdout and discards stderr. Restore terminal state with `Fini` on all normal, error and handled signal exits.
- Preserve the original ranked candidate slice. Filter a view of it by case-insensitive literal terms anywhere in the path. Clearing the input restores all candidates in their original order. This follows the [upstream picker's exact filtering and stable order](https://github.com/ajeetdsouza/zoxide/blob/v0.11.0/src/cmd/query.rs#L88-L107). Defer fuzzy scoring, advanced search syntax and previews.
- Show the filter, result count, score and path. Support arrows, Tab, Shift-Tab, Backspace, Ctrl-U, Enter, Escape and Ctrl-C. Handle resize, narrow screens, wide characters and control characters. Truncate visually from the left. Return the original entry by identity.
- On Enter, restore the terminal and print just the selected path plus a newline, adding the score only for `--score`. Cancel silently with exit 130. No initial candidates or no controlling terminal gives exit 1 and a diagnostic on stderr. An empty filtered view remains editable.
- Register Fish completions for `dragoon` and each active jump shortcut. Keep subcommand completion specific to `dragoon`. Keep ordinary local directory completion while typing the first argument. For `d api` followed by Space then Tab at the end of the line, use [Fish's commandline API](https://fishshell.com/docs/current/cmds/commandline.html) to pass the completed terms to the picker. Escape the chosen path with `string escape` before inserting it. Repaint on cancel without changing the buffer, cursor or directory. Avoid a global Tab binding.

**Acceptance test** — Finish the demo and verify identical selection and cancellation behavior through `dragoon -i`, `di` and `zi`. Run the same cases through Space-Tab in interactive Fish and check that unrelated completions still work. Exercise the picker state with Go unit tests, rendering with tcell's simulated screen and terminal restoration with a real pseudoterminal. Assert byte-for-byte clean stdout and verify another process can add a visit while the picker is open.

### 4. Complete shell support and history management

- Extend the working Fish behavior, including both shortcut pairs, to Zsh and Bash. Use a `chpwd` hook in Zsh. In Bash chain the existing prompt hook and record only working directory changes. Test repeated initialization and Space-Tab completion in Zsh and Bash 4.4+.
- Add `dragoon edit` using the same picker. Support reload, rank up/down and removal from history. Reopen the database for each action and update only the selected path in a fresh transaction. Preserve the filter on refresh. Never recreate a concurrently removed entry or delete files from disk.
- Offer an explicit `dragoon import zoxide PATH` for the 0.11.0 text format. Read the supplied file directly, validate it before committing and require an empty destination for v1. Preserve ranks and timestamps. Defer legacy binary formats and other importers.

**Acceptance test** — Import a fixture, verify scores after restart and check that the source file is byte-for-byte unchanged. Edit while another shell records visits and verify both changes survive.

### 5. Verify the release

Run `go test ./...`, `go test -race ./...` and `go vet ./...`. Build with `CGO_ENABLED=0` and exercise the release binary on macOS and Linux. Run shell tests in isolated homes with both external tools absent, then repeat with failing stand-ins named `fzf` and `zoxide` that log any invocation. Require zero calls.

Benchmark process startup, `add`, first-result queries, time to first picker frame and filtering at 100, 1,000 and 10,000 entries. Include unavailable mounts. If checking every candidate delays the picker, load results in cancellable batches while preserving score order. Document supported shells, installation, history import and how to remove the initialization line.

**Release criterion** — A fresh machine with Fish and the Go-built binary can complete the demo, edit history and use interactive completion. Require Fish integration tests on both macOS and Linux. No existing shell configuration or history is modified by installation.
