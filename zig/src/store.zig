//! Directory history in one file that each write replaces atomically. The
//! format and sync pattern match the Rust port's store, so both read the same
//! `history.bin`.
//!
//! Commits sync like bbolt's: once for the data, once for the pointer to it.
//! A write creates a new file, renames it over the old one and syncs the
//! directory. Opening and reading never sync. Readers need no lock because a
//! rename swaps the whole file at once. Writers serialize on a separate lock
//! file, since a rename would detach a lock taken on the data file itself.

const std = @import("std");
const sys = @import("sys.zig");

const Error = sys.Error;
const gpa = sys.gpa;

pub const Entry = struct {
    path: []const u8,
    rank: f64,
    last: i64,
};

// Layout, big endian: MAGIC, total rank (f64), entry count (u64), then per
// entry the path length (u32), path bytes, rank (f64) and last visit (i64).
const magic = "dragoon1";
const max_rank: f64 = 10000;
const lock_timeout_ms = 1000;
// bbolt polls its file lock at the same interval.
const lock_poll_ms = 50;

/// Entries sorted by path, like bbolt's iteration order.
const History = struct {
    entries: std.ArrayList(Entry) = .empty,
    total: f64 = 0,

    fn find(h: History, path: []const u8) struct { found: bool, index: usize } {
        const Ctx = struct {
            fn order(key: []const u8, e: Entry) std.math.Order {
                return std.mem.order(u8, key, e.path);
            }
        };
        const i = std.sort.lowerBound(Entry, h.entries.items, path, Ctx.order);
        const found = i < h.entries.items.len and std.mem.eql(u8, h.entries.items[i].path, path);
        return .{ .found = found, .index = i };
    }

    /// Store `e`, or remove its path when the rank is not positive.
    fn put(h: *History, e: Entry) Error!void {
        const at = h.find(e.path);
        if (e.rank <= 0) {
            if (at.found) _ = h.entries.orderedRemove(at.index);
            return;
        }
        if (!valid(e)) return sys.fail("invalid history entry \"{s}\"", .{e.path});
        if (at.found) {
            h.entries.items[at.index].rank = e.rank;
            h.entries.items[at.index].last = e.last;
        } else {
            try h.entries.insert(gpa, at.index, .{ .path = try gpa.dupe(u8, e.path), .rank = e.rank, .last = e.last });
        }
    }

    // Follow zoxide's aging rule: scale ranks to 90% of the limit and drop those below 1.
    fn age(h: *History) void {
        if (h.total <= max_rank) return;
        const factor = 0.9 * max_rank / h.total;
        var kept: usize = 0;
        h.total = 0;
        for (h.entries.items) |e| {
            const rank = e.rank * factor;
            if (rank < 1) continue;
            h.entries.items[kept] = .{ .path = e.path, .rank = rank, .last = e.last };
            h.total += rank;
            kept += 1;
        }
        h.entries.items.len = kept;
    }
};

pub fn valid(e: Entry) bool {
    return e.path.len > 0 and e.path[0] == '/' and std.unicode.utf8ValidateSlice(e.path) and
        std.mem.indexOfAny(u8, e.path, "\x00\r\n") == null and e.rank > 0 and std.math.isFinite(e.rank) and e.last >= 0;
}

fn decode(data: []const u8) ?History {
    if (!std.mem.startsWith(u8, data, magic)) return null;
    var r = Reader{ .data = data[magic.len..] };
    var h: History = .{ .total = @bitCast(r.int(u64) orelse return null) };
    const count = r.int(u64) orelse return null;
    if (count > data.len) return null;
    h.entries.ensureTotalCapacity(gpa, @intCast(count)) catch return null;
    for (0..@intCast(count)) |_| {
        const len = r.int(u32) orelse return null;
        const path = r.take(len) orelse return null;
        const e: Entry = .{
            .path = path,
            .rank = @bitCast(r.int(u64) orelse return null),
            .last = @bitCast(r.int(u64) orelse return null),
        };
        const sorted = h.entries.items.len == 0 or std.mem.order(u8, h.entries.getLast().path, path) == .lt;
        if (!valid(e) or !sorted) return null;
        h.entries.appendAssumeCapacity(e);
    }
    return if (r.data.len == 0) h else null;
}

const Reader = struct {
    data: []const u8,

    fn take(r: *Reader, n: usize) ?[]const u8 {
        if (r.data.len < n) return null;
        defer r.data = r.data[n..];
        return r.data[0..n];
    }

    fn int(r: *Reader, comptime T: type) ?T {
        const bytes = r.take(@sizeOf(T)) orelse return null;
        return std.mem.readInt(T, bytes[0..@sizeOf(T)], .big);
    }
};

fn encode(h: History) Error![]u8 {
    var size: usize = magic.len + 16;
    for (h.entries.items) |e| size += e.path.len + 20;
    const out = try gpa.alloc(u8, size);
    var i: usize = 0;
    const put = struct {
        fn bytes(buf: []u8, at: *usize, src: []const u8) void {
            @memcpy(buf[at.*..][0..src.len], src);
            at.* += src.len;
        }
        fn int(buf: []u8, at: *usize, comptime T: type, v: T) void {
            std.mem.writeInt(T, buf[at.*..][0..@sizeOf(T)], v, .big);
            at.* += @sizeOf(T);
        }
    };
    put.bytes(out, &i, magic);
    put.int(out, &i, u64, @bitCast(h.total));
    put.int(out, &i, u64, h.entries.items.len);
    for (h.entries.items) |e| {
        put.int(out, &i, u32, @intCast(e.path.len));
        put.bytes(out, &i, e.path);
        put.int(out, &i, u64, @bitCast(e.rank));
        put.int(out, &i, u64, @bitCast(e.last));
    }
    return out;
}

pub const Db = struct {
    path: []const u8,

    pub fn defaultLocation() Error!Db {
        const dir = if (sys.getenv("DRAGOON_DATA_DIR")) |d| (if (d.len > 0) try gpa.dupe(u8, d) else null) else null;
        const resolved = dir orelse blk: {
            if (sys.getenv("XDG_DATA_HOME")) |root| {
                if (root.len > 0 and root[0] == '/') break :blk try std.fmt.allocPrint(gpa, "{s}/dragoon", .{root});
            }
            const home = sys.getenv("HOME") orelse return sys.fail("$HOME is not defined", .{});
            if (home.len == 0) return sys.fail("$HOME is not defined", .{});
            break :blk try std.fmt.allocPrint(gpa, "{s}/.local/share/dragoon", .{home});
        };
        if (resolved.len == 0 or resolved[0] != '/') return sys.fail("DRAGOON_DATA_DIR must be absolute", .{});
        // A different name from the Go build's bbolt file keeps the formats apart.
        return .{ .path = try std.fmt.allocPrint(gpa, "{s}/history.bin", .{std.mem.trimEnd(u8, resolved, "/")}) };
    }

    fn sibling(db: Db, suffix: []const u8) Error![:0]u8 {
        return std.fmt.allocPrintSentinel(gpa, "{s}{s}", .{ db.path, suffix }, 0);
    }

    fn load(db: Db) Error!History {
        const path = try sys.dupeZ(db.path);
        defer gpa.free(path);
        const data = try sys.readFile(path) orelse return .{};
        return decode(data) orelse sys.fail("invalid history file \"{s}\"", .{db.path});
    }

    /// Entries in path order. They stay valid until the process exits.
    pub fn snapshot(db: Db) Error![]Entry {
        var h = try db.load();
        return h.entries.toOwnedSlice(gpa);
    }

    /// Run `update` under the writer lock and commit its changes durably.
    fn write(db: Db, context: anytype, comptime update: fn (@TypeOf(context), *History) Error!void) Error!void {
        const dir = std.fs.path.dirname(db.path) orelse return sys.fail("history path has no directory", .{});
        try sys.mkdirAll(dir);
        const lock_path = try db.sibling(".lock");
        defer gpa.free(lock_path);
        const lock = (try sys.open(lock_path, .write_create, false)).?;
        defer sys.close(lock);
        try sys.lockExclusive(lock, lock_timeout_ms, lock_poll_ms);

        var h = try db.load();
        try update(context, &h);
        const data = try encode(h);
        defer gpa.free(data);

        const tmp = try db.sibling(".tmp");
        defer gpa.free(tmp);
        const fd = (try sys.open(tmp, .write_truncate, false)).?;
        {
            defer sys.close(fd);
            try sys.writeAll(fd, data);
            try sys.syncData(fd, tmp);
        }
        const target = try sys.dupeZ(db.path);
        defer gpa.free(target);
        try sys.rename(tmp, target);
        const dir_z = try sys.dupeZ(dir);
        defer gpa.free(dir_z);
        const dir_fd = (try sys.open(dir_z, .read, false)).?;
        defer sys.close(dir_fd);
        try sys.syncData(dir_fd, dir);
    }

    const Change = struct {
        paths: []const []const u8,
        kind: union(enum) { visit: i64, remove, adjust: f64 },
    };

    fn apply(change: Change, h: *History) Error!void {
        for (change.paths) |path| {
            const at = h.find(path);
            var e: Entry = if (at.found) h.entries.items[at.index] else .{ .path = path, .rank = 0, .last = 0 };
            const before = e.rank;
            switch (change.kind) {
                .visit => |now| {
                    e.rank += 1;
                    e.last = now;
                },
                .remove => e.rank = 0,
                // Adjust uses the latest rank and never resurrects a removed directory.
                .adjust => |delta| if (e.rank > 0) {
                    e.rank += delta;
                },
            }
            try h.put(e);
            h.total += @max(0, e.rank) - before;
        }
        h.age();
    }

    pub fn visit(db: Db, paths: []const []const u8, now: i64) Error!void {
        return db.write(Change{ .paths = paths, .kind = .{ .visit = now } }, apply);
    }

    pub fn remove(db: Db, paths: []const []const u8) Error!void {
        return db.write(Change{ .paths = paths, .kind = .remove }, apply);
    }

    pub fn adjust(db: Db, path: []const u8, delta: f64) Error!void {
        return db.write(Change{ .paths = &.{path}, .kind = .{ .adjust = delta } }, apply);
    }

    /// Read zoxide 0.11's tab-separated database. Parse and validate
    /// everything before taking the write lock, including paths containing tabs.
    pub fn importZoxide(db: Db, source: []const u8) Error!void {
        var rows: std.ArrayList(Entry) = .empty;
        var seen: std.StringHashMapUnmanaged(void) = .empty;
        var total: f64 = 0;
        var lines = std.mem.splitScalar(u8, source, '\n');
        while (lines.next()) |raw| {
            if (lines.index == null and raw.len == 0) break; // final newline
            var line = if (std.mem.endsWith(u8, raw, "\r")) raw[0 .. raw.len - 1] else raw;
            if (rows.items.len == 0 and std.mem.startsWith(u8, line, "\u{feff}")) line = line[3..];
            const bad = sys.fail("invalid or duplicate zoxide record on line {d}", .{rows.items.len + 1});
            var fields = std.mem.splitScalar(u8, line, '\t');
            const stamp = fields.next().?;
            const weight = fields.next() orelse "";
            const path = fields.rest();
            const last = std.fmt.parseInt(i64, stamp, 10) catch return bad;
            const rank = std.fmt.parseFloat(f64, weight) catch return bad;
            const e: Entry = .{ .path = path, .rank = rank, .last = last };
            total += rank;
            if (!valid(e) or std.math.isInf(total)) return bad;
            if ((try seen.getOrPut(gpa, path)).found_existing) return bad;
            try rows.append(gpa, e);
        }
        const Import = struct {
            rows: []const Entry,
            total: f64,
            fn apply(self: @This(), h: *History) Error!void {
                if (h.entries.items.len != 0) return sys.fail("import requires empty history", .{});
                for (self.rows) |e| try h.put(e);
                h.total = self.total;
            }
        };
        return db.write(Import{ .rows = rows.items, .total = total }, Import.apply);
    }
};

const testing = std.testing;

fn tempDb(name: []const u8) !Db {
    const dir = try std.fmt.allocPrint(gpa, "/tmp/dragoon-zig-store-{s}-{d}", .{ name, std.c.getpid() });
    const cmd = try std.fmt.allocPrintSentinel(gpa, "rm -rf {s}", .{dir}, 0);
    _ = system(cmd.ptr);
    return .{ .path = try std.fmt.allocPrint(gpa, "{s}/data/history.bin", .{dir}) };
}

extern "c" fn system(cmd: [*:0]const u8) c_int;

fn expectEntries(db: Db, want: []const Entry) !void {
    const got = try db.snapshot();
    try testing.expectEqual(want.len, got.len);
    for (want, got) |w, g| {
        try testing.expectEqualStrings(w.path, g.path);
        try testing.expectEqual(w.rank, g.rank);
        try testing.expectEqual(w.last, g.last);
    }
}

test "visits" {
    const db = try tempDb("visits");
    try expectEntries(db, &.{});
    try testing.expect(sys.stat(try sys.dupeZ(db.path)) == null);
    try db.visit(&.{ "/a", "/a" }, 1234);
    try testing.expectError(error.Failed, db.visit(&.{ "/a", "/invalid\npath" }, 1234));
    try expectEntries(db, &.{.{ .path = "/a", .rank = 2, .last = 1234 }});
    try db.adjust("/a", 1);
    try expectEntries(db, &.{.{ .path = "/a", .rank = 3, .last = 1234 }});
    try db.remove(&.{"/a"});
    try db.adjust("/a", 1);
    try expectEntries(db, &.{});
}

test "import and age" {
    const db = try tempDb("import");
    const fixture = "123\t0009999.00\t/a\tb\n124\t0000001.00\t/c\n";
    for ([_][]const u8{ fixture ++ "broken", fixture ++ fixture, "0\tNaN\t/a", "0\t1\trelative" }) |bad| {
        try testing.expectError(error.Failed, db.importZoxide(bad));
        try expectEntries(db, &.{});
    }
    try db.importZoxide(fixture);
    try testing.expectError(error.Failed, db.importZoxide(fixture));
    const got = try db.snapshot();
    try testing.expectEqual(@as(usize, 2), got.len);
    try testing.expectEqualStrings("/a\tb", got[0].path);
    try db.visit(&.{"/a\tb"}, 400);
    const aged = try db.snapshot();
    try testing.expectEqual(@as(usize, 1), aged.len);
    try testing.expect(aged[0].rank >= 8999 and aged[0].rank <= 9000);
}

test "rejects damaged files" {
    const db = try tempDb("damaged");
    try db.visit(&.{"/a"}, 1);
    const path = try sys.dupeZ(db.path);
    const data = (try sys.readFile(path)).?;
    const fd = (try sys.open(path, .write_truncate, false)).?;
    try sys.writeAll(fd, data[0 .. data.len - 1]);
    sys.close(fd);
    try testing.expectError(error.Failed, db.snapshot());
    try testing.expectError(error.Failed, db.visit(&.{"/b"}, 1));
}
