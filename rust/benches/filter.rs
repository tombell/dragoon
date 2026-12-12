//! Mirrors BenchmarkFilter in internal/picker: two case-insensitive terms
//! against mixed-case paths, keeping one in ten, reusing the index vector.
//! Prints the median of five runs, each timed for at least 300 ms.

use std::alloc::{GlobalAlloc, Layout, System};
use std::hint::black_box;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{Duration, Instant};

use dragoon::picker::Model;
use dragoon::search::Row;

struct Counting;

static ALLOCS: AtomicU64 = AtomicU64::new(0);
static BYTES: AtomicU64 = AtomicU64::new(0);

unsafe impl GlobalAlloc for Counting {
    unsafe fn alloc(&self, layout: Layout) -> *mut u8 {
        ALLOCS.fetch_add(1, Ordering::Relaxed);
        BYTES.fetch_add(layout.size() as u64, Ordering::Relaxed);
        unsafe { System.alloc(layout) }
    }

    unsafe fn dealloc(&self, ptr: *mut u8, layout: Layout) {
        unsafe { System.dealloc(ptr, layout) }
    }
}

#[global_allocator]
static GLOBAL: Counting = Counting;

const RUNS: usize = 5;
const TARGET: Duration = Duration::from_millis(300);

fn main() {
    for n in [100, 1000, 10000] {
        let rows = (0..n)
            .map(|i| Row {
                path: format!("/home/dev/Work/team-{}/Project-{i:05}", i % 10),
                score: 0.0,
            })
            .collect();
        let mut m = Model::new(rows);
        m.filter = "team-3 project".into();
        m.apply();
        assert_eq!(m.visible.len(), n / 10);

        let mut times = Vec::with_capacity(RUNS);
        let (mut allocs, mut bytes) = (0, 0);
        for _ in 0..RUNS {
            let (mut iters, start) = (0u64, Instant::now());
            let (a0, b0) = (ALLOCS.load(Ordering::Relaxed), BYTES.load(Ordering::Relaxed));
            while start.elapsed() < TARGET {
                black_box(&mut m).apply();
                iters += 1;
            }
            times.push(start.elapsed().as_nanos() as f64 / iters as f64);
            allocs = (ALLOCS.load(Ordering::Relaxed) - a0) / iters;
            bytes = (BYTES.load(Ordering::Relaxed) - b0) / iters;
        }
        times.sort_by(f64::total_cmp);
        println!(
            "BenchmarkFilter/entries={n:<6} {:>12.0} ns/op {bytes:>10} B/op {allocs:>8} allocs/op",
            times[RUNS / 2]
        );
    }
}
