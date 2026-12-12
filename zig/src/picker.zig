//! Present ranked directories on the controlling terminal.

const std = @import("std");
const search = @import("search.zig");
const sys = @import("sys.zig");
const text = @import("text.zig");

const Row = search.Row;
const Allocator = std.mem.Allocator;

/// History edits available from `dragoon edit`.
pub const Action = enum { reload, rank_up, rank_down, remove };

/// Apply an action to the selected path and return a fresh snapshot.
pub const Edit = struct {
    context: *anyopaque,
    run: *const fn (context: *anyopaque, action: Action, path: []const u8) sys.Error![]Row,
};

pub const Key = union(enum) {
    up,
    down,
    enter,
    escape,
    backspace,
    ctrl: u8,
    rune: u21,
};

pub const Model = struct {
    gpa: Allocator,
    rows: []const Row,
    visible: std.ArrayList(usize) = .empty,
    filter: std.ArrayList(u8) = .empty,
    cursor: usize = 0,
    top: usize = 0,

    pub fn init(gpa: Allocator, rows: []const Row) Allocator.Error!Model {
        var m: Model = .{ .gpa = gpa, .rows = rows };
        try m.apply();
        return m;
    }

    /// Keep the rows whose lowercased path contains every filter word. Like
    /// the Go and Rust builds, this lowercases each path into a new buffer.
    pub fn apply(m: *Model) Allocator.Error!void {
        m.visible.clearRetainingCapacity();
        const filter = try text.lower(m.gpa, m.filter.items);
        defer m.gpa.free(filter);
        var terms: std.ArrayList([]const u8) = .empty;
        defer terms.deinit(m.gpa);
        var words = Words{ .s = filter };
        while (words.next()) |word| try terms.append(m.gpa, word);
        rows: for (m.rows, 0..) |row, i| {
            const path = try text.lower(m.gpa, row.path);
            defer m.gpa.free(path);
            for (terms.items) |term| if (std.mem.indexOf(u8, path, term) == null) continue :rows;
            try m.visible.append(m.gpa, i);
        }
        m.cursor = 0;
        m.top = 0;
    }

    fn selected(m: Model) ?Row {
        if (m.cursor >= m.visible.items.len) return null;
        return m.rows[m.visible.items[m.cursor]];
    }

    fn handle(m: *Model, key: Key) Allocator.Error!void {
        const n = m.visible.items.len;
        switch (key) {
            .down => {
                if (n > 0) m.cursor = (m.cursor + 1) % n;
                return;
            },
            .up => {
                if (n > 0) m.cursor = (m.cursor + n - 1) % n;
                return;
            },
            .ctrl => |ch| switch (ch) {
                'i' => return m.handle(.down),
                'u' => m.filter.clearRetainingCapacity(),
                else => return,
            },
            .backspace => {
                var i = m.filter.items.len;
                while (i > 0) {
                    i -= 1;
                    if (m.filter.items[i] & 0xC0 != 0x80) break;
                }
                m.filter.items.len = i;
            },
            .rune => |cp| {
                if (text.isControl(cp)) return;
                var buf: [4]u8 = undefined;
                const len = std.unicode.utf8Encode(cp, &buf) catch return;
                try m.filter.appendSlice(m.gpa, buf[0..len]);
            },
            else => return,
        }
        try m.apply();
    }

    fn refresh(m: *Model, rows: []const Row) Allocator.Error!void {
        const path = if (m.selected()) |row| row.path else null;
        const pos = m.cursor;
        m.rows = rows;
        try m.apply();
        if (m.visible.items.len > 0) m.cursor = @min(pos, m.visible.items.len - 1);
        if (path) |p| for (m.visible.items, 0..) |r, i| {
            if (std.mem.eql(u8, rows[r].path, p)) {
                m.cursor = i;
                break;
            }
        };
    }

    /// Render a full frame as one buffer of escape sequences.
    fn draw(m: *Model, frame: *std.ArrayList(u8), w: usize, h: usize, editing: bool) Allocator.Error!void {
        const gpa = m.gpa;
        frame.clearRetainingCapacity();
        try frame.appendSlice(gpa, "\x1b[?25l");
        if (w < 1 or h < 1) {
            try frame.appendSlice(gpa, "\x1b[H\x1b[2J");
            return;
        }
        var arena_state = std.heap.ArenaAllocator.init(gpa);
        defer arena_state.deinit();
        const arena = arena_state.allocator();
        const lines = try arena.alloc([]const u8, h);
        @memset(lines, "");

        const title = try std.fmt.allocPrint(arena, "dragoon  {d}/{d}", .{ m.visible.items.len, m.rows.len });
        lines[0] = try std.fmt.allocPrint(arena, "\x1b[1;38;5;14m{s}", .{head(title, w)});
        const prompt = try std.fmt.allocPrint(arena, "› {s}", .{try tail(arena, m.filter.items, @as(isize, @intCast(w)) - 3)});
        if (h > 1) lines[1] = head(prompt, w);
        const height = h -| 3;
        m.top = @max(@min(m.top, m.cursor), (m.cursor + 1) -| height);
        var i = m.top;
        while (i < @min(m.top + height, m.visible.items.len)) : (i += 1) {
            const r = m.rows[m.visible.items[i]];
            const current = i == m.cursor;
            var prefix: std.ArrayList(u8) = .empty;
            try prefix.appendSlice(arena, if (current) "› " else "  ");
            if (w >= 24) {
                var buf: [64]u8 = undefined;
                try prefix.appendSlice(arena, sys.formatScore(&buf, 7, r.score));
                try prefix.appendSlice(arena, "  ");
            }
            const room = @as(isize, @intCast(w)) - @as(isize, @intCast(text.width(prefix.items)));
            const line = try std.fmt.allocPrint(arena, "{s}{s}", .{ prefix.items, try tail(arena, r.path, room) });
            lines[i - m.top + 2] = try std.fmt.allocPrint(arena, "{s}{s}", .{ if (current) "\x1b[7m" else "", head(line, w) });
        }
        if (m.visible.items.len == 0 and height > 0) lines[2] = head("  No matches", w);
        const hint = if (editing) "^W +1   ^S -1   ^D remove   ^R reload   Esc done" else "↑↓ move   Enter jump   Esc cancel";
        if (h > 2) lines[h - 1] = try std.fmt.allocPrint(arena, "\x1b[2m{s}", .{head(hint, w)});
        for (lines, 1..) |line, y| try frame.print(gpa, "\x1b[{d};1H{s}\x1b[0m\x1b[K", .{ y, line });
        if (h > 1) try frame.print(gpa, "\x1b[2;{d}H\x1b[?25h", .{@min(w - 1, text.width(prompt)) + 1});
    }
};

/// Split on Unicode whitespace like Go's strings.Fields.
const Words = struct {
    s: []const u8,
    i: usize = 0,

    fn next(it: *Words) ?[]const u8 {
        while (it.i < it.s.len) {
            const d = text.decode(it.s[it.i..]);
            if (!text.isSpace(d.cp)) break;
            it.i += d.len;
        }
        if (it.i >= it.s.len) return null;
        const start = it.i;
        while (it.i < it.s.len) {
            const d = text.decode(it.s[it.i..]);
            if (text.isSpace(d.cp)) break;
            it.i += d.len;
        }
        return it.s[start..it.i];
    }
};

/// Clip from the left without splitting a grapheme or emitting control codes.
fn tail(gpa: Allocator, input: []const u8, width: isize) Allocator.Error![]const u8 {
    if (width <= 0) return "";
    const limit: usize = @intCast(width);
    var clean: std.ArrayList(u8) = .empty;
    var i: usize = 0;
    while (i < input.len) {
        const d = text.decode(input[i..]);
        if (text.isControl(d.cp)) try clean.appendSlice(gpa, "\u{FFFD}") else try clean.appendSlice(gpa, input[i .. i + d.len]);
        i += d.len;
    }
    const s = clean.items;
    var w = text.width(s);
    if (w <= limit) return s;
    var g: text.Graphemes = .{ .s = s };
    while (g.next()) |cluster| {
        w -= cluster.width;
        if (w < limit) return std.fmt.allocPrint(gpa, "…{s}", .{s[cluster.end..]});
    }
    return "";
}

/// Clip from the right like a screen that ignores cells past its edge.
fn head(s: []const u8, width: usize) []const u8 {
    var used: usize = 0;
    var g: text.Graphemes = .{ .s = s };
    while (g.next()) |cluster| {
        used += cluster.width;
        if (used > width) return s[0..cluster.start];
    }
    return s;
}

/// Decode one key from terminal input. Returns the key and the bytes used.
/// A lone Escape at the end of a read is the Escape key, as in crossterm.
pub fn parseKey(buf: []const u8) struct { key: ?Key, len: usize } {
    const b = buf[0];
    if (b == 0x1b) {
        if (buf.len == 1) return .{ .key = .escape, .len = 1 };
        if (buf[1] == '[' or buf[1] == 'O') {
            var end: usize = 2;
            while (end < buf.len and !(buf[end] >= 0x40 and buf[end] <= 0x7E)) end += 1;
            if (end >= buf.len) return .{ .key = null, .len = buf.len };
            const key: ?Key = if (end == 2) switch (buf[2]) {
                'A' => .up,
                'B' => .down,
                'Z' => .up,
                else => null,
            } else null;
            return .{ .key = key, .len = end + 1 };
        }
        // Alt with another key: ignored, like the other builds.
        return .{ .key = null, .len = 1 + parseKey(buf[1..]).len };
    }
    return switch (b) {
        '\r', '\n' => .{ .key = .enter, .len = 1 },
        0x7F, 0x08 => .{ .key = .backspace, .len = 1 },
        '\t' => .{ .key = .down, .len = 1 },
        0x00...0x07, 0x0B...0x0C, 0x0E...0x1A, 0x1C...0x1F => .{ .key = .{ .ctrl = b + 0x60 }, .len = 1 },
        else => blk: {
            const d = text.decode(buf);
            break :blk .{ .key = .{ .rune = d.cp }, .len = d.len };
        },
    };
}

/// Run the picker. Null means the editor closed with Escape.
pub fn run(gpa: Allocator, rows: []const Row, edit: ?Edit) sys.Error!?Row {
    var term = try sys.Terminal.open();
    defer term.restore();
    const signals = try sys.SignalPipe.install();
    try sys.writeAll(term.fd, "\x1b[?1049h");
    defer sys.writeAll(term.fd, "\x1b[0m\x1b[?25h\x1b[?1049l") catch {};
    var size = try term.size();
    const editing = edit != null;
    var m = try Model.init(gpa, rows);
    var frame: std.ArrayList(u8) = .empty;
    var input: [256]u8 = undefined;
    while (true) {
        try m.draw(&frame, size[0], size[1], editing);
        try sys.writeAll(term.fd, frame.items);
        const ready = try sys.waitReadable(term.fd, signals.read_fd);
        if (ready[1]) {
            const pending = signals.drain();
            if (pending.cancel) return error.Cancelled;
            if (pending.resize) size = try term.size();
        }
        if (!ready[0]) continue;
        const n = try sys.read(term.fd, &input);
        var i: usize = 0;
        while (i < n) {
            const parsed = parseKey(input[i..n]);
            i += parsed.len;
            const key = parsed.key orelse continue;
            const action: Action = switch (key) {
                .escape => return if (editing) null else error.Cancelled,
                .enter => {
                    if (!editing) if (m.selected()) |row| return row;
                    continue;
                },
                .ctrl => |ch| switch (ch) {
                    'c' => return error.Cancelled,
                    'r' => .reload,
                    'w' => .rank_up,
                    's' => .rank_down,
                    'd' => .remove,
                    else => {
                        try m.handle(key);
                        continue;
                    },
                },
                else => {
                    try m.handle(key);
                    continue;
                },
            };
            const e = edit orelse continue;
            if (action != .reload and m.visible.items.len == 0) continue;
            const path = if (m.selected()) |row| row.path else "";
            try m.refresh(try e.run(e.context, action, path));
        }
    }
}

const testing = std.testing;

fn testRow(path: []const u8) Row {
    return .{ .path = path, .score = 0 };
}

test "filter and selection" {
    var m = try Model.init(testing.allocator, &.{ testRow("/work/api"), testRow("/play/Api") });
    defer m.visible.deinit(testing.allocator);
    defer m.filter.deinit(testing.allocator);
    try m.handle(.up);
    try testing.expectEqualStrings("/play/Api", m.selected().?.path);
    const swapped = [_]Row{ m.rows[1], m.rows[0] };
    try m.refresh(&swapped);
    try testing.expectEqual(@as(usize, 0), m.cursor);
    for ("api WORKx") |ch| try m.handle(.{ .rune = ch });
    try m.handle(.down);
    try testing.expectEqual(@as(usize, 0), m.visible.items.len);
    try m.handle(.backspace);
    try testing.expectEqual(@as(usize, 1), m.visible.items.len);
    try testing.expectEqualStrings("/work/api", m.selected().?.path);
    try m.handle(.{ .ctrl = 'u' });
    try testing.expectEqual(@as(usize, 2), m.visible.items.len);
    try testing.expectEqualStrings("/play/Api", m.selected().?.path);
}

test "small screen" {
    const path = "/a/very/long/directory/\x1b[31m日本語";
    var m = try Model.init(sys.gpa, &.{testRow(path)});
    var frame: std.ArrayList(u8) = .empty;
    for ([_][2]usize{ .{ 1, 1 }, .{ 6, 4 }, .{ 60, 10 } }) |size| {
        try m.draw(&frame, size[0], size[1], false);
        try testing.expectEqualStrings(path, m.selected().?.path);
        try testing.expect(std.mem.indexOf(u8, frame.items, "\x1b[31m") == null);
    }
    const got = try tail(sys.gpa, path, 7);
    try testing.expectEqualStrings("…日本語", got);
    try testing.expectEqual(@as(usize, 7), text.width(got));
}

test "key decoding" {
    try testing.expectEqual(Key.escape, parseKey("\x1b").key.?);
    try testing.expectEqual(Key.up, parseKey("\x1b[A").key.?);
    try testing.expectEqual(@as(u8, 'w'), parseKey("\x17\x1b").key.?.ctrl);
    try testing.expectEqual(@as(u21, 0x65E5), parseKey("日").key.?.rune);
}
