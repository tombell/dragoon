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
- **Picker startup.** Timing begins before process launch and includes opening a 120 × 24 pseudoterminal. It stops when the footer first offers **Enter jump**, so a loading screen with no selectable path does not count. The harness presses Enter and verifies the exact selected path on stdout after timing. The `--all` control shows the same local candidates while bypassing directory checks.
- **Filtering.** Each update applies two case-insensitive terms to mixed-case paths, retaining one in ten. It reuses the visible-index slice and excludes terminal drawing. At 10,000 rows the filter allocated about 480 KB across 10,001 allocations per update.

## Loading picker results in batches

The Go picker now displays available directories while [search](../internal/search/search.go) checks the remaining paths in rank order. It applies the current filter to each new batch. Selecting a directory or cancelling stops the scan without waiting for an outstanding filesystem call. A slow high-ranked path can still delay lower-ranked results.

These measurements compare `ac1225f` with the batched picker on the same Apple M5, using Go 1.27.5 and 10,000 entries. Each value is the median of five runs of 25 launches with the same benchmark harness.

| Time to first selectable frame | Before | Batched |
| --- | ---: | ---: |
| Local directories | 21.84 ms | 6.74 ms |
| Local directories with `--all` | 8.03 ms | 5.94 ms |
| Highest-ranked half unavailable | 18.20 ms | 10.49 ms |

## Where to investigate next

The allocation profile attributed over 99% of bytes to `strings.ToLower` in [the picker](../internal/picker/picker.go). Caching folded paths for the life of the picker could reduce repeated allocations. The measured filter already takes under a millisecond, so weigh any improvement against the extra memory and startup work.

## Compare the Rust and Zig ports

[`rust/`](../rust) and [`zig/`](../zig) hold ports of the same CLI for performance comparison. They use the same shell templates, ranking, matching and picker behavior. They also share a storage format, so both read the same `history.bin`. The Rust picker uses crossterm. The Zig port calls libc directly instead of `std.Io`. It handles terminal input itself and waits with `select(2)` because macOS `poll(2)` does not wake for terminal devices.

Run `mise install` to get the Go, Rust and Zig versions pinned in [`mise.toml`](../mise.toml). Then build each port and run the same harness against it. `DRAGOON_TEST_BIN` replaces the Go build in the CLI benchmark and the process-level integration tests. The harness seeds history through each binary's `import zoxide` command.

```sh
cargo build --release --manifest-path rust/Cargo.toml
(cd zig && zig build --release)
for bin in rust/target/release/dragoon zig/zig-out/bin/dragoon
    DRAGOON_TEST_BIN=$PWD/$bin go test -run '^$' -bench '^BenchmarkCLI$' -benchtime=25x -count=5 ./cmd/dragoon
    DRAGOON_TEST_BIN=$PWD/$bin go test -run 'TestFish|TestInteractive|TestConcurrentProcesses|TestPickerTerminal|TestConcurrentEditor|TestImportAcrossProcesses|TestShellInit' ./cmd/dragoon
end
cargo bench --manifest-path rust/Cargo.toml --bench filter
(cd zig && zig build bench --release)
```

The loop uses Fish syntax. Unit tests run with `cargo test` in `rust/` and `zig build test` in `zig/`.

[`blood/`](../blood) holds a [Blood](https://github.com/anomalyco/blood) port, measured [separately](#blood-results). It reads and writes the same `history.bin`, and its picker loads rows in batches like the current Go picker. Blood is pre-alpha and is not in `mise.toml`, so install the toolchain version pinned in [`blood/package.blood`](../blood/package.blood) separately, then build and test it:

```fish
cd blood
blood build -o dragoon
blood test
cd ..
env DRAGOON_TEST_BIN=$PWD/blood/dragoon go test -count=1 ./cmd/dragoon
```

Benchmark it with:

```fish
env DRAGOON_TEST_BIN=$PWD/blood/dragoon go test -run '^$' -bench '^BenchmarkCLI$' -benchtime=25x -count=5 ./cmd/dragoon
cd blood
blood bench --min-ms 300 --samples 5
```

Run `blood/gen-templates.sh` after changing a shell template in `internal/shell/`. A unit test fails while the generated copy is stale.

### Storage

Both ports keep history in `history.bin`, separate from the Go build's `history.db`. Their stores ([Rust](../rust/src/store.rs), [Zig](../zig/src/store.zig)) sync like bbolt so that write timings compare the languages rather than the storage engines. bbolt syncs twice per commit: once after writing pages and once after writing its meta page. The ports write a new file and sync it. They then rename the file over the old one and sync the directory. None of the stores sync on open or close. Readers take no lock because the rename replaces the file atomically. Writers wait up to one second on `history.bin.lock`, polling every 50 ms like bbolt.

The ports rewrite the whole file on every commit, while bbolt writes only the changed pages. With 10,000 entries under the benchmark's temporary paths, that is about 1 MB per visit. A first Rust version used redb, which also syncs when it opens and closes the file. That made each visit 28–38 ms, about 2.5× slower than Go.

### Results

This comparison predates the Go picker’s batched loading. The numbers come from back-to-back runs on an Apple M5 with macOS 27.2.1, Go 1.27.5, Rust 1.100.1 and Zig 0.17.1, with the Go application unchanged since `62aeceb`. Each number is the median of five runs. The `cargo bench` and `zig build bench` runners mirror `BenchmarkFilter`, timing at least 300 ms per run.

| Operation | Entries | Go | Rust | Zig |
| --- | ---: | ---: | ---: | ---: |
| Warm startup | | 2.45 ms | 2.12 ms | 1.84 ms |
| First matching path | 100 | 2.52 ms | 1.94 ms | 1.83 ms |
| | 1,000 | 2.92 ms | 2.16 ms | 2.06 ms |
| | 10,000 | 6.72 ms | 4.75 ms | 4.29 ms |
| First picker frame | 100 | 3.33 ms | 2.16 ms | 2.10 ms |
| | 1,000 | 4.67 ms | 3.30 ms | 3.27 ms |
| | 10,000 | 21.68 ms | 17.58 ms | 16.65 ms |
| First picker frame with `--all` | 10,000 | 7.51 ms | 4.60 ms | 3.74 ms |
| First matching path with missing volume | 10,000 | 11.12 ms | 8.83 ms | 8.26 ms |
| First picker frame with missing volume | 10,000 | 18.20 ms | 14.90 ms | 13.48 ms |
| Record a visit | 100 | 16.59 ms | 13.16 ms | 13.33 ms |
| | 1,000 | 11.52 ms | 11.64 ms | 13.58 ms |
| | 10,000, with aging | 13.70 ms | 13.86 ms | 14.25 ms |
| | 9,999, without aging | 11.07 ms | 14.00 ms | 13.81 ms |
| Filter an open picker | 100 | 5.69 µs | 1.39 µs | 4.02 µs |
| | 1,000 | 56.51 µs | 13.32 µs | 39.07 µs |
| | 10,000 | 570.12 µs | 132.02 µs | 391.68 µs |

**Reads.** Both ports beat Go on every read path, and Zig is a little faster than Rust. At 10,000 entries Zig's first query took 4.29 ms against Rust's 4.75 ms, and its first frame with `--all` took 3.74 ms against 4.60 ms. Their run-to-run ranges did not overlap. At 100 and 1,000 entries all three are within about 1 ms of process startup. Directory checks still cost about 13 ms of each 10,000-entry first frame, so system calls dominate there.

**Filtering.** All three builds allocate one lowercased copy per row. Rust and Zig both allocate 10,002 times and 350 KB per update, and Go allocates 10,001 times and 480 KB. Rust is about 3× faster than Zig. A profile of the Zig filter put about half its time in `std.mem.indexOf`. For haystacks under 52 bytes, Zig's standard library compares the needle at every offset. Go and Rust first scan for a candidate byte. The Zig port keeps the standard library search so the numbers reflect each language's standard library.

**Writes.** With matching sync patterns, writes take about the same time in every build, because the two full syncs dominate each visit. Ranges overlap at 1,000 entries and at 10,000 with aging. At 100 entries both ports were faster than Go in every run: 10.1–14.0 ms against 15.2–18.3 ms. One possible cause is that the seeded bbolt file is small enough that each visit grows it, and bbolt syncs again when the file grows. At 9,999 entries without aging the order flips: both ports were slower in every run, 13.7–14.8 ms against 10.9–12.1 ms. bbolt rewrites only a few pages there, while the ports rewrite the whole file. With aging, bbolt rewrites every entry too and the gap closes.

### Blood results

These compare the Blood port with the Go build at `26296cf`, on an Apple M5 with Go 1.27.5 and Blood 0.0.19. Both pickers load rows in batches, so don't compare these numbers with the Rust and Zig table above. CLI numbers are medians of eight runs of 25 launches, alternating between the two builds. Filter numbers are medians of five samples of at least 300 ms.

| Operation | Entries | Go | Blood |
| --- | ---: | ---: | ---: |
| Warm startup | | 2.89 ms | 1.87 ms |
| First matching path | 100 | 2.71 ms | 1.87 ms |
| | 1,000 | 3.22 ms | 2.22 ms |
| | 10,000 | 6.82 ms | 3.53 ms |
| First picker frame | 100 | 3.31 ms | 2.08 ms |
| | 1,000 | 3.63 ms | 2.22 ms |
| | 10,000 | 6.18 ms | 3.21 ms |
| First picker frame with `--all` | 10,000 | 6.31 ms | 3.31 ms |
| First matching path with missing volume | 10,000 | 11.60 ms | 7.65 ms |
| First picker frame with missing volume | 10,000 | 10.87 ms | 7.40 ms |
| Record a visit | 100 | 15.65 ms | 10.81 ms |
| | 1,000 | 10.86 ms | 11.09 ms |
| | 10,000, with aging | 13.91 ms | 11.97 ms |
| | 9,999, without aging | 11.04 ms | 13.48 ms |
| Filter an open picker | 100 | 5.82 µs | 3.00 µs |
| | 1,000 | 57.33 µs | 29.99 µs |
| | 10,000 | 597.12 µs | 306.39 µs |

Blood is about 1 ms faster to start, which accounts for most of the gap at 100 and 1,000 entries. At 10,000 entries its queries and first frames take about half as long as Go's with local directories. Filtering is also about twice as fast. Writes are mixed, as with the other ports: the two builds use different storage formats and disk syncs dominate. Ranges overlap at 1,000 entries and at 9,999 without aging.
