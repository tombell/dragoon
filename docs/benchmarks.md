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
