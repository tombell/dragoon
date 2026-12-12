//! Lexical path helpers matching Go's path/filepath on Unix.

const std = @import("std");
const sys = @import("sys.zig");
const text = @import("text.zig");

const gpa = sys.gpa;

/// Go's `filepath.Abs`: join with the working directory and clean.
pub fn abs(path: []const u8) sys.Error![]u8 {
    if (path.len > 0 and path[0] == '/') return clean(path);
    const wd = try getwd();
    const joined = try std.fmt.allocPrint(gpa, "{s}/{s}", .{ wd, path });
    defer gpa.free(joined);
    return clean(joined);
}

/// Go's `os.Getwd` prefers `$PWD` when it names the current directory, which
/// keeps logical paths through symlinks.
fn getwd() sys.Error![]const u8 {
    if (sys.getenv("PWD")) |pwd| {
        if (pwd.len > 0 and pwd[0] == '/') {
            const z = try sys.dupeZ(pwd);
            defer gpa.free(z);
            if (sys.stat(z)) |a| if (sys.stat(".")) |b| {
                if (a.dev == b.dev and a.ino == b.ino) return pwd;
            };
        }
    }
    return sys.getcwd();
}

/// Go's `filepath.Clean` for absolute paths.
pub fn clean(path: []const u8) sys.Error![]u8 {
    var parts: std.ArrayList([]const u8) = .empty;
    defer parts.deinit(gpa);
    var it = std.mem.splitScalar(u8, path, '/');
    while (it.next()) |part| {
        if (part.len == 0 or std.mem.eql(u8, part, ".")) continue;
        if (std.mem.eql(u8, part, "..")) {
            _ = parts.pop();
        } else try parts.append(gpa, part);
    }
    var out: std.ArrayList(u8) = .empty;
    if (parts.items.len == 0) try out.append(gpa, '/');
    for (parts.items) |part| {
        try out.append(gpa, '/');
        try out.appendSlice(gpa, part);
    }
    return out.toOwnedSlice(gpa);
}

pub const BadPattern = error{BadPattern};

/// Go's `filepath.Match`: `*` and `?` stay within one path component.
pub fn glob(pattern_in: []const u8, name_in: []const u8) BadPattern!bool {
    var pattern = pattern_in;
    var name = name_in;
    outer: while (pattern.len > 0) {
        const chunk = scanChunk(pattern);
        pattern = chunk.rest;
        if (chunk.star and chunk.chunk.len == 0) return std.mem.indexOfScalar(u8, name, '/') == null;
        if (try matchChunk(chunk.chunk, name)) |t| {
            if (t.len == 0 or pattern.len > 0) {
                name = t;
                continue;
            }
        }
        if (chunk.star) {
            var i: usize = 0;
            while (i < name.len and name[i] != '/') : (i += 1) {
                if (try matchChunk(chunk.chunk, name[i + 1 ..])) |t| {
                    if (pattern.len == 0 and t.len > 0) continue;
                    name = t;
                    continue :outer;
                }
            }
        }
        // Report syntax errors in the rest of the pattern before failing.
        while (pattern.len > 0) {
            const next = scanChunk(pattern);
            pattern = next.rest;
            _ = try matchChunk(next.chunk, "");
        }
        return false;
    }
    return name.len == 0;
}

fn scanChunk(pattern_in: []const u8) struct { star: bool, chunk: []const u8, rest: []const u8 } {
    var pattern = pattern_in;
    var star = false;
    while (pattern.len > 0 and pattern[0] == '*') {
        pattern = pattern[1..];
        star = true;
    }
    var in_range = false;
    var i: usize = 0;
    scan: while (i < pattern.len) : (i += 1) {
        switch (pattern[i]) {
            '\\' => if (i + 1 < pattern.len) {
                i += 1;
            },
            '[' => in_range = true,
            ']' => in_range = false,
            '*' => if (!in_range) break :scan,
            else => {},
        }
    }
    return .{ .star = star, .chunk = pattern[0..i], .rest = pattern[i..] };
}

/// Returns the rest of `s` after a match, or null when the chunk fails.
fn matchChunk(chunk_in: []const u8, s_in: []const u8) BadPattern!?[]const u8 {
    var chunk = chunk_in;
    var s = s_in;
    var failed = false;
    while (chunk.len > 0) {
        if (!failed and s.len == 0) failed = true;
        switch (chunk[0]) {
            '[' => {
                var r: u21 = 0;
                if (!failed) {
                    const d = text.decode(s);
                    r = d.cp;
                    s = s[d.len..];
                }
                chunk = chunk[1..];
                const negated = chunk.len > 0 and chunk[0] == '^';
                if (negated) chunk = chunk[1..];
                var matched = false;
                var ranges: usize = 0;
                while (true) {
                    if (chunk.len > 0 and chunk[0] == ']' and ranges > 0) {
                        chunk = chunk[1..];
                        break;
                    }
                    const lo = try getEsc(chunk);
                    chunk = lo.rest;
                    var hi = lo.cp;
                    if (chunk[0] == '-') {
                        const h = try getEsc(chunk[1..]);
                        hi = h.cp;
                        chunk = h.rest;
                    }
                    if (lo.cp <= r and r <= hi) matched = true;
                    ranges += 1;
                }
                if (matched == negated) failed = true;
            },
            '?' => {
                if (!failed) {
                    if (s[0] == '/') failed = true;
                    s = s[text.decode(s).len..];
                }
                chunk = chunk[1..];
            },
            else => {
                if (chunk[0] == '\\') {
                    chunk = chunk[1..];
                    if (chunk.len == 0) return error.BadPattern;
                }
                if (!failed) {
                    if (chunk[0] != s[0]) failed = true;
                    s = s[1..];
                }
                chunk = chunk[1..];
            },
        }
    }
    return if (failed) null else s;
}

fn getEsc(chunk_in: []const u8) BadPattern!struct { cp: u21, rest: []const u8 } {
    var chunk = chunk_in;
    if (chunk.len == 0 or chunk[0] == '-' or chunk[0] == ']') return error.BadPattern;
    if (chunk[0] == '\\') {
        chunk = chunk[1..];
        if (chunk.len == 0) return error.BadPattern;
    }
    const d = text.decode(chunk);
    if (d.cp == 0xFFFD and d.len == 1) return error.BadPattern;
    const rest = chunk[d.len..];
    if (rest.len == 0) return error.BadPattern;
    return .{ .cp = d.cp, .rest = rest };
}

const testing = std.testing;

test "clean absolute paths" {
    for ([_][2][]const u8{ .{ "/a/./b/../c/", "/a/c" }, .{ "/../a", "/a" }, .{ "//", "/" }, .{ "/a//b", "/a/b" } }) |tc| {
        try testing.expectEqualStrings(tc[1], try clean(tc[0]));
    }
}

test "glob like Go" {
    const cases = [_]struct { pattern: []const u8, name: []const u8, want: ?bool }{
        .{ .pattern = "/tmp/skip*", .name = "/tmp/skip-this", .want = true },
        .{ .pattern = "/tmp/*", .name = "/tmp/a/b", .want = false },
        .{ .pattern = "/tmp/*/b", .name = "/tmp/a/b", .want = true },
        .{ .pattern = "/h/[a-c]?", .name = "/h/bx", .want = true },
        .{ .pattern = "/h/[^a-c]", .name = "/h/b", .want = false },
        .{ .pattern = "/h/\\*", .name = "/h/*", .want = true },
        .{ .pattern = "/h/[", .name = "/h/x", .want = null },
        .{ .pattern = "/h/x[", .name = "/h/y", .want = null },
    };
    for (cases) |tc| {
        const got: ?bool = glob(tc.pattern, tc.name) catch null;
        try testing.expectEqual(tc.want, got);
    }
}
