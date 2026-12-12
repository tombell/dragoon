# Dragoon performance

## Reproduce the baseline

Run these commands separately from the repository root to avoid contention between benchmarks.

```sh
go test -run '^$' -bench '^BenchmarkCLI$' -benchtime=25x -count=5 ./cmd/dragoon
go test -run '^$' -bench '^BenchmarkFilter$' -benchtime=300ms -count=5 ./internal/picker
```

Both benchmarks use synthetic data. The [CLI benchmark](../cmd/dragoon/benchmark_test.go) builds a temporary binary with `CGO_ENABLED=0` and `-trimpath`, warms it once, and launches a new process for each operation. It creates temporary directories and history files without reading user history. The [filter benchmark](../internal/picker/benchmark_test.go) runs in memory.

## Baseline

Measured on an Apple M5 running macOS arm64 with Go 1.27.5, using the application at `1f9d07f`. Each number is the median of five runs' mean times per operation. Compare runs on the same machine and filesystem. CI enforces no timing limits.

Warm startup (`dragoon --version`) took **2.44 ms**.

| Operation | 100 entries | 1,000 entries | 10,000 entries |
| --- | ---: | ---: | ---: |
| Record a visit | 17.65 ms | 12.55 ms | 13.67 ms |
| First matching path | 2.50 ms | 2.82 ms | 6.55 ms |
| First picker frame | 3.24 ms | 5.19 ms | 21.50 ms |
| First picker frame with `--all` | 3.12 ms | 3.49 ms | 7.28 ms |
| First matching path with missing volume | 2.55 ms | 3.27 ms | 10.87 ms |
| First picker frame with missing volume | 3.20 ms | 4.99 ms | 17.45 ms |
| Filter an open picker | 5.73 µs | 56.27 µs | 566.56 µs |

## What the benchmarks measure

- **Visits.** Each directory starts with one visit. The harness restores the original database outside each timed interval. At 10,000 entries every update triggers aging and prunes the other one-visit entries. The same update with 9,999 entries took 12.18 ms. Write costs varied across sizes, so the small differences merit a repeat on the target disk before drawing conclusions.
- **Queries.** The term `project` matches every entry. Each invocation must return exactly the highest-ranked available path. The missing-volume case renames the parent of the top half of the ranked paths. This simulates an unmounted volume with immediate local lookup failures. A stalled network filesystem can behave very differently.
- **Picker startup.** Timing begins before process launch and includes opening a 120 × 24 pseudoterminal. It stops when the footer of the first frame arrives. The harness presses Enter and verifies the exact selected path on stdout after timing. The `--all` control shows the same local candidates while bypassing directory checks.
- **Filtering.** Each update applies two case-insensitive terms to mixed-case paths, retaining one in ten. It reuses the visible-index slice and excludes terminal drawing. At 10,000 rows the filter allocated about 480 KB across 10,001 allocations per update.

## Where to investigate next

Directory checks added about **14.2 ms** to the first frame at 10,000 entries. [Search](../internal/search/search.go) checks every candidate before the picker opens. Prioritize measuring this on slow mounts and consider loading ranked results in cancellable batches. Keep the ordinary query's early exit.

The allocation profile attributed over 99% of bytes to `strings.ToLower` in [the picker](../internal/picker/picker.go). Caching folded paths for the life of the picker could reduce repeated allocations. The measured filter already takes under a millisecond, so weigh any improvement against the extra memory and startup work.

## Compare the Rust port

[`rust/`](../rust) holds a Rust port of the same CLI for performance comparison. It uses the same shell templates, ranking, matching and picker behavior. Its picker uses crossterm. Install the pinned toolchain from [`rust-toolchain.toml`](../rust/rust-toolchain.toml), then build it and run the same harness against it. `DRAGOON_TEST_BIN` replaces the Go build in the CLI benchmark and the process-level integration tests. The harness seeds history through each binary's `import zoxide` command.

```sh
cargo build --release --manifest-path rust/Cargo.toml
DRAGOON_TEST_BIN=$PWD/rust/target/release/dragoon go test -run '^$' -bench '^BenchmarkCLI$' -benchtime=25x -count=5 ./cmd/dragoon
DRAGOON_TEST_BIN=$PWD/rust/target/release/dragoon go test -run 'TestFish|TestInteractive|TestConcurrentProcesses|TestPickerTerminal|TestConcurrentEditor|TestImportAcrossProcesses|TestShellInit' ./cmd/dragoon
cargo bench --manifest-path rust/Cargo.toml --bench filter
```

### Storage

The port keeps history in `history.bin`, separate from the Go build's `history.db`. Its [store](../rust/src/store.rs) syncs like bbolt so that write timings compare the languages rather than the storage engines. bbolt syncs twice per commit: once after writing pages and once after writing its meta page. The port writes a new file and syncs it. It then renames the file over the old one and syncs the directory. Neither store syncs on open or close. Readers take no lock because the rename replaces the file atomically. Writers wait up to one second on `history.bin.lock`, polling every 50 ms like bbolt.

The port rewrites the whole file on every commit, while bbolt writes only the changed pages. With 10,000 entries under the benchmark's temporary paths, that is about 1 MB per visit. A first version used redb, which also syncs when it opens and closes the file. That made each visit 28–38 ms, about 2.5× slower than Go.

### Results

These numbers come from back-to-back runs on an Apple M5 with macOS 27.2.1, Go 1.27.5 and Rust 1.100.1, using the application at `62aeceb`. Each number is the median of five runs. Ratios above 1 favor Rust. The Rust `cargo bench` runner mirrors `BenchmarkFilter`, timing at least 300 ms per run.

| Operation | Entries | Go | Rust | Go ÷ Rust |
| --- | ---: | ---: | ---: | ---: |
| Warm startup | | 3.03 ms | 1.83 ms | 1.66× |
| First matching path | 100 | 2.58 ms | 2.10 ms | 1.22× |
| | 1,000 | 2.98 ms | 2.62 ms | 1.14× |
| | 10,000 | 6.88 ms | 4.73 ms | 1.46× |
| First picker frame | 100 | 3.37 ms | 2.24 ms | 1.51× |
| | 1,000 | 4.98 ms | 4.04 ms | 1.23× |
| | 10,000 | 21.42 ms | 18.32 ms | 1.17× |
| First picker frame with `--all` | 10,000 | 8.13 ms | 4.59 ms | 1.77× |
| First matching path with missing volume | 10,000 | 12.06 ms | 8.70 ms | 1.39× |
| First picker frame with missing volume | 10,000 | 18.42 ms | 15.47 ms | 1.19× |
| Record a visit | 100 | 15.29 ms | 13.85 ms | 1.10× |
| | 1,000 | 10.96 ms | 12.38 ms | 0.89× |
| | 10,000, with aging | 13.99 ms | 13.85 ms | 1.01× |
| | 9,999, without aging | 11.75 ms | 14.03 ms | 0.84× |
| Filter an open picker | 100 | 5.68 µs | 1.40 µs | 4.07× |
| | 1,000 | 56.80 µs | 13.32 µs | 4.26× |
| | 10,000 | 573.31 µs | 132.50 µs | 4.33× |

Rust wins every read path. At 10,000 entries both builds spend about 14 ms on directory checks before the first frame, so system calls dominate there. The filter allocates once per row in both languages: 10,002 allocations and 350 KB per update in Rust against 10,001 and 480 KB in Go. The 4× gap comes from lowercasing and substring search rather than allocation count.

With matching sync patterns, writes take about the same time in both builds. The two full syncs dominate each visit. Run-to-run ranges overlap at 100, 1,000 and 10,000 entries. The exception is 9,999 entries without aging, where Rust was slower in every run: 13.5–14.1 ms against 11.1–12.0 ms. bbolt rewrites only a few pages there, while the port rewrites the whole file. With aging, bbolt rewrites every entry too and the gap closes.
