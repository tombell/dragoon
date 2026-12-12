//! Match ordered path fragments and rank directory visits.

const std = @import("std");
const store = @import("store.zig");
const sys = @import("sys.zig");
const text = @import("text.zig");

const Entry = store.Entry;
const gpa = sys.gpa;

pub const Row = struct {
    path: []const u8,
    score: f64,
};

pub const Query = struct {
    words: []const []const u8 = &.{},
    base: []const u8 = "",
    exclude: []const u8 = "",
    all: bool = false,
    first: bool = false,

    /// `now` is in nanoseconds since the Unix epoch, read once per query.
    pub fn run(q: Query, entries: []const Entry, now: i128) sys.Error![]Row {
        const terms = try gpa.alloc([]u8, q.words.len);
        for (q.words, terms) |word, *term| term.* = try text.lower(gpa, word);
        const base = std.mem.trimEnd(u8, q.base, "/");

        var candidates: std.ArrayList(Entry) = .empty;
        defer candidates.deinit(gpa);
        for (entries) |e| {
            if (std.mem.eql(u8, e.path, q.exclude)) continue;
            if (q.base.len > 0 and !std.mem.eql(u8, e.path, q.base) and
                !(std.mem.startsWith(u8, e.path, base) and e.path.len > base.len and e.path[base.len] == '/')) continue;
            if (!try matches(e.path, terms)) continue;
            try candidates.append(gpa, .{ .path = e.path, .rank = score(e, now), .last = e.last });
        }
        std.mem.sort(Entry, candidates.items, {}, struct {
            fn lessThan(_: void, a: Entry, b: Entry) bool {
                if (a.rank != b.rank) return a.rank > b.rank;
                if (a.last != b.last) return a.last > b.last;
                return std.mem.order(u8, a.path, b.path) == .lt;
            }
        }.lessThan);

        var out: std.ArrayList(Row) = .empty;
        for (candidates.items) |e| {
            if (!q.all and !sys.isDir(e.path)) continue;
            try out.append(gpa, .{ .path = e.path, .score = e.rank });
            if (q.first) break;
        }
        return out.toOwnedSlice(gpa);
    }
};

const hour: i128 = std.time.ns_per_hour;

fn score(e: Entry, now: i128) f64 {
    const age = now - @as(i128, e.last) * std.time.ns_per_s;
    if (age < hour) return e.rank * 4;
    if (age < 24 * hour) return e.rank * 2;
    if (age < 7 * 24 * hour) return e.rank / 2;
    return e.rank / 4;
}

fn matches(path: []const u8, terms: []const []const u8) sys.Error!bool {
    if (terms.len == 0) return true;
    const lowered = try text.lower(gpa, path);
    defer gpa.free(lowered);
    var rest: []const u8 = lowered;
    // Search from the right so the last term can reach the final component.
    var i = terms.len;
    while (i > 0) {
        i -= 1;
        const pos = std.mem.lastIndexOf(u8, rest, terms[i]) orelse return false;
        if (i == terms.len - 1 and std.mem.indexOfScalar(u8, rest[pos + terms[i].len ..], '/') != null) return false;
        rest = rest[0..pos];
    }
    return true;
}

const testing = std.testing;
const second = std.time.ns_per_s;

test "score boundaries" {
    const now: i64 = 1_800_000_000;
    const cases = [_]struct { age: i64, want: f64 }{
        .{ .age = -3600, .want = 8 }, .{ .age = 3599, .want = 8 },        .{ .age = 3600, .want = 4 },
        .{ .age = 86400, .want = 1 }, .{ .age = 7 * 86400, .want = 0.5 },
    };
    for (cases) |tc| {
        try testing.expectEqual(tc.want, score(.{ .path = "/", .rank = 2, .last = now - tc.age }, @as(i128, now) * second));
    }
}

test "ordered words" {
    const cases = [_]struct { path: []const u8, words: []const u8, want: bool }{
        .{ .path = "/Work/API", .words = "work api", .want = true },
        .{ .path = "/work/api/tests", .words = "work api", .want = false },
        .{ .path = "/work/api", .words = "work/", .want = true },
        .{ .path = "/work/api/tests", .words = "work/", .want = false },
        .{ .path = "/foo/bar", .words = "foo o bar", .want = false },
        .{ .path = "/foo/bar", .words = "bar foo", .want = false },
        .{ .path = "/foo/bar", .words = "oo/ba", .want = true },
        .{ .path = "/foo/bar", .words = "", .want = true },
    };
    for (cases) |tc| {
        var terms: std.ArrayList([]const u8) = .empty;
        var it = std.mem.tokenizeScalar(u8, tc.words, ' ');
        while (it.next()) |w| try terms.append(gpa, w);
        try testing.expectEqual(tc.want, try matches(tc.path, terms.items));
    }
}

test "query order and first existing" {
    const now: i128 = 1_800_000_000 * second;
    const rows = [_]Entry{
        .{ .path = "/workshop/a", .rank = 50, .last = 0 }, .{ .path = "/work/b", .rank = 1, .last = 2 },
        .{ .path = "/work/a", .rank = 1, .last = 2 },      .{ .path = "/work/c", .rank = 1, .last = 3 },
        .{ .path = "/work/d", .rank = 90, .last = 0 },     .{ .path = "/tmp", .rank = 1, .last = 0 },
    };
    const got = try (Query{ .base = "/work", .exclude = "/work/d", .all = true }).run(&rows, now);
    try testing.expectEqual(@as(usize, 3), got.len);
    for (got, [_][]const u8{ "/work/c", "/work/a", "/work/b" }) |row, want| {
        try testing.expectEqualStrings(want, row.path);
        try testing.expectEqual(@as(f64, 0.25), row.score);
    }
    const missing = [_]Entry{ .{ .path = "/tmp/missing-dragoon", .rank = 99, .last = 0 }, .{ .path = "/tmp", .rank = 1, .last = 0 } };
    const first = try (Query{ .first = true }).run(&missing, now);
    try testing.expectEqual(@as(usize, 1), first.len);
    try testing.expectEqualStrings("/tmp", first[0].path);
}
