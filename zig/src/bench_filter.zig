//! Mirrors BenchmarkFilter in internal/picker: two case-insensitive terms
//! against mixed-case paths, keeping one in ten, reusing the index list.
//! Prints the median of five runs, each timed for at least 300 ms.

const std = @import("std");
const picker = @import("picker.zig");
const search = @import("search.zig");
const sys = @import("sys.zig");

/// Counts allocations made through libc malloc, like the Rust runner.
const Counting = struct {
    allocs: u64 = 0,
    bytes: u64 = 0,

    fn allocator(self: *Counting) std.mem.Allocator {
        return .{ .ptr = self, .vtable = &.{ .alloc = alloc, .resize = resize, .remap = remap, .free = free } };
    }

    fn alloc(ctx: *anyopaque, len: usize, alignment: std.mem.Alignment, ret: usize) ?[*]u8 {
        const self: *Counting = @ptrCast(@alignCast(ctx));
        self.allocs += 1;
        self.bytes += len;
        return std.heap.c_allocator.rawAlloc(len, alignment, ret);
    }

    fn resize(_: *anyopaque, memory: []u8, alignment: std.mem.Alignment, new_len: usize, ret: usize) bool {
        return std.heap.c_allocator.rawResize(memory, alignment, new_len, ret);
    }

    fn remap(_: *anyopaque, memory: []u8, alignment: std.mem.Alignment, new_len: usize, ret: usize) ?[*]u8 {
        return std.heap.c_allocator.rawRemap(memory, alignment, new_len, ret);
    }

    fn free(_: *anyopaque, memory: []u8, alignment: std.mem.Alignment, ret: usize) void {
        std.heap.c_allocator.rawFree(memory, alignment, ret);
    }
};

const runs = 5;
const target_ns = 300 * std.time.ns_per_ms;

pub fn main() !void {
    var counting: Counting = .{};
    const gpa = counting.allocator();
    for ([_]usize{ 100, 1000, 10000 }) |n| {
        const rows = try std.heap.c_allocator.alloc(search.Row, n);
        for (rows, 0..) |*row, i| {
            row.* = .{ .path = try std.fmt.allocPrint(std.heap.c_allocator, "/home/dev/Work/team-{d}/Project-{d:0>5}", .{ i % 10, i }), .score = 0 };
        }
        var m = try picker.Model.init(gpa, rows);
        try m.filter.appendSlice(gpa, "team-3 project");
        try m.apply();
        if (m.visible.items.len != n / 10) return error.WrongMatches;

        var times: [runs]f64 = undefined;
        var allocs: u64 = 0;
        var bytes: u64 = 0;
        for (&times) |*t| {
            const start = sys.nowNanos();
            const a0 = counting.allocs;
            const b0 = counting.bytes;
            var iters: u64 = 0;
            while (sys.nowNanos() - start < target_ns) : (iters += 1) {
                try m.apply();
                std.mem.doNotOptimizeAway(m.visible.items.ptr);
            }
            t.* = @as(f64, @floatFromInt(sys.nowNanos() - start)) / @as(f64, @floatFromInt(iters));
            allocs = (counting.allocs - a0) / iters;
            bytes = (counting.bytes - b0) / iters;
        }
        std.mem.sort(f64, &times, {}, std.sort.asc(f64));
        var buf: [160]u8 = undefined;
        const line = try std.fmt.bufPrint(&buf, "BenchmarkFilter/entries={d:<6} {d:>12.0} ns/op {d:>10} B/op {d:>8} allocs/op\n", .{ n, times[runs / 2], bytes, allocs });
        try sys.writeAll(1, line);
    }
}
