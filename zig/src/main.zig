//! A Zig port of Dragoon for comparing performance with the Go build.
//! Dispatch subcommands, handle streams and map errors to exit codes.

const std = @import("std");
const paths = @import("paths.zig");
const picker = @import("picker.zig");
const search = @import("search.zig");
const shell = @import("shell.zig");
const store = @import("store.zig");
const sys = @import("sys.zig");

const Error = sys.Error;
const gpa = sys.gpa;
const Row = search.Row;
const Query = search.Query;
const Db = store.Db;

const help =
    \\Dragoon — jump to a directory
    \\
    \\  dragoon init {fish|bash|zsh} [--cmd PREFIX]
    \\  dragoon add [--] PATH...         Record visits
    \\  dragoon remove [--] PATH...      Forget directories
    \\  dragoon query [FLAGS] [--] [WORDS...]
    \\  dragoon edit                     Manage history
    \\  dragoon import zoxide FILE       Read a zoxide 0.11 db.txt into empty history
    \\
    \\Query flags
    \\  -i, --interactive    Pick a match
    \\  -l, --list           Print all matches
    \\  -s, --score          Include scores
    \\  -a, --all            Include missing directories
    \\      --base-dir DIR   Limit results to a subtree
    \\      --exclude DIR    Skip a directory
    \\
    \\Enable dragoon, d, di, z and zi in your shell
    \\  Fish   dragoon init fish | source
    \\  Bash   eval "$(dragoon init bash)"
    \\  Zsh    eval "$(dragoon init zsh)"
    \\
;

pub fn main(init: std.process.Init.Minimal) u8 {
    var args: std.ArrayList([]const u8) = .empty;
    var it = init.args.iterate();
    _ = it.skip();
    while (it.next()) |arg| args.append(gpa, arg) catch return 1;

    var out: std.ArrayList(u8) = .empty;
    const result = run(args.items, &out);
    // Write output even on failure, like the Go build's streaming writes.
    sys.writeAll(1, out.items) catch {};
    result catch |err| switch (err) {
        error.Cancelled => return 130,
        error.OutOfMemory => {
            sys.writeAll(2, "dragoon: out of memory\n") catch {};
            return 1;
        },
        error.Failed => {
            var buf: [4200]u8 = undefined;
            const line = std.fmt.bufPrint(&buf, "dragoon: {s}\n", .{sys.message}) catch "dragoon: error\n";
            sys.writeAll(2, line) catch {};
            return 1;
        },
    };
    return 0;
}

fn eql(a: []const u8, b: []const u8) bool {
    return std.mem.eql(u8, a, b);
}

fn nowSeconds() i64 {
    return @intCast(@divFloor(sys.nowNanos(), std.time.ns_per_s));
}

pub fn run(all_args: []const []const u8, out: *std.ArrayList(u8)) Error!void {
    if (all_args.len == 0) return out.appendSlice(gpa, help);
    const cmd = all_args[0];
    var args = all_args[1..];
    if (eql(cmd, "help") or eql(cmd, "-h") or eql(cmd, "--help")) return out.appendSlice(gpa, help);
    if (eql(cmd, "--version") or eql(cmd, "-V")) return out.appendSlice(gpa, "dragoon 0.0.0 (zig)\n");
    if (eql(cmd, "init")) return shell.init(args, out);

    const db = try Db.defaultLocation();
    if (eql(cmd, "add") or eql(cmd, "remove")) {
        if (args.len > 0 and eql(args[0], "--")) args = args[1..];
        if (args.len == 0) return sys.fail("{s} requires a directory", .{cmd});
        const adding = eql(cmd, "add");
        const dirs = try directories(args, adding);
        if (dirs.len == 0) return;
        return if (adding) db.visit(dirs, nowSeconds()) else db.remove(dirs);
    }
    if (eql(cmd, "query")) return query(db, args, out);
    if (eql(cmd, "edit")) {
        if (args.len != 0) return sys.fail("usage: dragoon edit", .{});
        return edit(db);
    }
    if (eql(cmd, "import")) {
        if (args.len != 2 or !eql(args[0], "zoxide")) return sys.fail("usage: dragoon import zoxide FILE", .{});
        const path = try sys.dupeZ(args[1]);
        const data = try sys.readFile(path) orelse return sys.fail("open {s}: no such file or directory", .{args[1]});
        return db.importZoxide(data);
    }
    return sys.fail("unknown command \"{s}\" (for jumps, see shell setup in 'dragoon --help')", .{cmd});
}

fn resolveSymlinks() bool {
    const v = sys.getenv("DRAGOON_RESOLVE_SYMLINKS") orelse return false;
    return eql(v, "1");
}

fn directories(args: []const []const u8, adding: bool) Error![]const []const u8 {
    const home = sys.getenv("HOME");
    const custom = sys.getenv("DRAGOON_EXCLUDE_DIRS");
    var patterns: std.ArrayList([]const u8) = .empty;
    if (custom) |raw| if (raw.len > 0) {
        var split = std.mem.splitScalar(u8, raw, ':');
        while (split.next()) |p| try patterns.append(gpa, p);
    };
    var out: std.ArrayList([]const u8) = .empty;
    next: for (args) |arg| {
        if (arg.len == 0) return sys.fail("empty directory name", .{});
        var path = try paths.abs(arg);
        if (adding and custom == null and home != null and eql(home.?, path)) continue;
        if (resolveSymlinks()) {
            if (sys.realpath(path)) |resolved| {
                path = resolved;
            } else if (adding) return sys.fail("{s}: {s}", .{ path, sys.errnoText() });
        }
        if (adding) {
            for (patterns.items) |pattern| {
                const hit = paths.glob(pattern, path) catch return sys.fail("syntax error in pattern", .{});
                if (hit) continue :next;
            }
            const z = try sys.dupeZ(path);
            const id = sys.stat(z) orelse return sys.fail("stat {s}: {s}", .{ path, sys.errnoText() });
            if (!id.dir) return sys.fail("\"{s}\" is not a directory", .{path});
        }
        try out.append(gpa, path);
    }
    return out.items;
}

const Flags = struct {
    list: bool = false,
    interactive: bool = false,
    score: bool = false,
    help: bool = false,
    query: Query = .{},
};

/// Parse like Go's flag package: single or double dashes, `=value`, and
/// parsing stops at the first word or `--`.
fn parseFlags(args: []const []const u8) Error!Flags {
    var flags: Flags = .{};
    var i: usize = 0;
    while (i < args.len) {
        const arg = args[i];
        if (eql(arg, "--")) {
            i += 1;
            break;
        }
        if (arg.len < 2 or arg[0] != '-') break;
        i += 1;
        const body = if (std.mem.startsWith(u8, arg, "--")) arg[2..] else arg[1..];
        if (body.len == 0 or body[0] == '-' or body[0] == '=') return sys.fail("bad flag syntax: {s}", .{arg});
        const eq = std.mem.indexOfScalar(u8, body, '=');
        const name = if (eq) |e| body[0..e] else body;
        const value: ?[]const u8 = if (eq) |e| body[e + 1 ..] else null;
        if (eql(name, "base-dir") or eql(name, "exclude")) {
            const v = value orelse blk: {
                if (i >= args.len) return sys.fail("flag needs an argument: -{s}", .{name});
                i += 1;
                break :blk args[i - 1];
            };
            if (eql(name, "base-dir")) flags.query.base = v else flags.query.exclude = v;
            continue;
        }
        const target: *bool = if (eql(name, "l") or eql(name, "list"))
            &flags.list
        else if (eql(name, "i") or eql(name, "interactive"))
            &flags.interactive
        else if (eql(name, "a") or eql(name, "all"))
            &flags.query.all
        else if (eql(name, "s") or eql(name, "score"))
            &flags.score
        else if (eql(name, "h") or eql(name, "help"))
            &flags.help
        else
            return sys.fail("flag provided but not defined: -{s}", .{name});
        const v = value orelse "true";
        target.* = for ([_][]const u8{ "1", "t", "T", "true", "TRUE", "True" }) |yes| {
            if (eql(v, yes)) break true;
        } else for ([_][]const u8{ "0", "f", "F", "false", "FALSE", "False" }) |no| {
            if (eql(v, no)) break false;
        } else return sys.fail("invalid boolean value \"{s}\" for -{s}", .{ v, name });
    }
    flags.query.words = args[i..];
    return flags;
}

/// Accept combined short flags like -ls. Leave option values and words intact.
fn expandFlags(args: []const []const u8) Error![]const []const u8 {
    var out: std.ArrayList([]const u8) = .empty;
    var i: usize = 0;
    while (i < args.len) : (i += 1) {
        const arg = args[i];
        if (eql(arg, "--") or arg.len == 0 or arg[0] != '-') {
            try out.appendSlice(gpa, args[i..]);
            break;
        }
        const combined = arg.len > 2 and arg[1] != '-' and for (arg[1..]) |ch| {
            if (std.mem.indexOfScalar(u8, "ilsa", ch) == null) break false;
        } else true;
        if (combined) {
            for (arg[1..]) |ch| try out.append(gpa, try std.fmt.allocPrint(gpa, "-{c}", .{ch}));
        } else {
            try out.append(gpa, arg);
            if ((eql(arg, "--base-dir") or eql(arg, "--exclude")) and i + 1 < args.len) {
                i += 1;
                try out.append(gpa, args[i]);
            }
        }
    }
    return out.items;
}

fn query(db: Db, args: []const []const u8, out: *std.ArrayList(u8)) Error!void {
    var flags = try parseFlags(try expandFlags(args));
    if (flags.help) return out.appendSlice(gpa, help);
    if (flags.interactive and flags.list) return sys.fail("choose either --list or --interactive", .{});
    var q = &flags.query;
    q.first = !flags.list and !flags.interactive;
    for ([_]*[]const u8{ &q.base, &q.exclude }) |dir| {
        if (dir.len == 0) continue;
        var path = try paths.abs(dir.*);
        if (resolveSymlinks()) if (sys.realpath(path)) |resolved| {
            path = resolved;
        };
        dir.* = path;
    }
    var rows = try q.run(try db.snapshot(), sys.nowNanos());
    if (rows.len == 0 and !flags.list) return sys.fail("no match found", .{});
    var chosen: [1]Row = undefined;
    if (flags.interactive) {
        chosen[0] = try picker.run(gpa, rows, null) orelse return error.Cancelled;
        rows = &chosen;
    }
    for (rows) |row| {
        if (flags.score) {
            var buf: [64]u8 = undefined;
            try out.appendSlice(gpa, sys.formatScore(&buf, 6, row.score));
            try out.append(gpa, ' ');
        }
        try out.appendSlice(gpa, row.path);
        try out.append(gpa, '\n');
    }
}

fn edit(db: Db) Error!void {
    const Editor = struct {
        db: Db,
        fn reload(context: *anyopaque, action: picker.Action, path: []const u8) Error![]Row {
            const self: *@This() = @ptrCast(@alignCast(context));
            switch (action) {
                .rank_up => try self.db.adjust(path, 1),
                .rank_down => try self.db.adjust(path, -1),
                .remove => try self.db.remove(&.{path}),
                .reload => {},
            }
            return (Query{ .all = true }).run(try self.db.snapshot(), sys.nowNanos());
        }
    };
    var editor: Editor = .{ .db = db };
    const rows = try Editor.reload(&editor, .reload, "");
    _ = try picker.run(gpa, rows, .{ .context = &editor, .run = Editor.reload });
}

test {
    _ = paths;
    _ = picker;
    _ = search;
    _ = shell;
    _ = store;
    _ = @import("text.zig");
}

test "parse query flags like Go" {
    const testing = std.testing;
    const f = try parseFlags(try expandFlags(&.{ "-ls", "--base-dir", "/w", "-exclude=/x", "api", "-i" }));
    try testing.expect(f.list and f.score and !f.interactive);
    try testing.expectEqualStrings("/w", f.query.base);
    try testing.expectEqualStrings("/x", f.query.exclude);
    try testing.expectEqual(@as(usize, 2), f.query.words.len);
    const g = try parseFlags(try expandFlags(&.{ "--all", "--", "-api" }));
    try testing.expect(g.query.all);
    try testing.expectEqualStrings("-api", g.query.words[0]);
    for ([_][]const []const u8{ &.{"--unknown"}, &.{"--exclude"}, &.{"-l=maybe"} }) |bad| {
        try testing.expectError(error.Failed, parseFlags(try expandFlags(bad)));
    }
}
