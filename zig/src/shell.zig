//! Emit functions that change the calling shell's directory.
//!
//! The templates are shared with the Go build. They only use `{{range .}}`,
//! `{{.}}`, `{{end}}` and `{{template "init.sh" .}}`, which this expands.

const std = @import("std");
const sys = @import("sys.zig");

const gpa = sys.gpa;

const fish = @embedFile("init.fish");
const sh = @embedFile("init.sh");
const bash = @embedFile("init.bash");
const zsh = @embedFile("init.zsh");

const usage = "usage: dragoon init {fish|bash|zsh} [--cmd PREFIX]";

pub fn init(args: []const []const u8, out: *std.ArrayList(u8)) sys.Error!void {
    if (args.len == 0) return sys.fail("{s}", .{usage});
    const template = if (std.mem.eql(u8, args[0], "fish"))
        fish
    else if (std.mem.eql(u8, args[0], "bash"))
        bash
    else if (std.mem.eql(u8, args[0], "zsh"))
        zsh
    else
        return sys.fail("{s}", .{usage});
    var custom: [1][]const u8 = undefined;
    const prefixes: []const []const u8 = switch (args.len) {
        1 => &.{ "d", "z" },
        3 => blk: {
            if (!std.mem.eql(u8, args[1], "--cmd")) return sys.fail("{s}", .{usage});
            const name = args[2];
            if (!identifier(name) or std.mem.eql(u8, name, "dragoon") or std.mem.eql(u8, name, "cd")) {
                return sys.fail("invalid shortcut \"{s}\"", .{name});
            }
            custom[0] = name;
            break :blk &custom;
        },
        else => return sys.fail("{s}", .{usage}),
    };
    try render(template, prefixes, out);
}

fn identifier(name: []const u8) bool {
    if (name.len == 0 or !(std.ascii.isAlphabetic(name[0]) or name[0] == '_')) return false;
    for (name[1..]) |ch| if (!(std.ascii.isAlphanumeric(ch) or ch == '_')) return false;
    return true;
}

fn render(template: []const u8, prefixes: []const []const u8, out: *std.ArrayList(u8)) sys.Error!void {
    var rest = template;
    while (std.mem.indexOf(u8, rest, "{{")) |start| {
        try out.appendSlice(gpa, rest[0..start]);
        const end = start + (std.mem.indexOf(u8, rest[start..], "}}") orelse @panic("unterminated action")) + 2;
        const action = rest[start..end];
        if (std.mem.eql(u8, action, "{{template \"init.sh\" .}}")) {
            try render(sh, prefixes, out);
            rest = rest[end..];
        } else if (std.mem.eql(u8, action, "{{range .}}")) {
            const close = std.mem.indexOf(u8, rest[end..], "{{end}}") orelse @panic("unterminated range");
            const body = rest[end .. end + close];
            for (prefixes) |prefix| {
                const expanded = try std.mem.replaceOwned(u8, gpa, body, "{{.}}", prefix);
                defer gpa.free(expanded);
                try out.appendSlice(gpa, expanded);
            }
            rest = rest[end + close + "{{end}}".len ..];
        } else @panic("unsupported template action");
    }
    try out.appendSlice(gpa, rest);
}

const testing = std.testing;

test "renders every shell" {
    for ([_][]const u8{ "fish", "bash", "zsh" }) |name| {
        var out: std.ArrayList(u8) = .empty;
        try init(&.{ name, "--cmd", "j" }, &out);
        try testing.expect(std.mem.indexOf(u8, out.items, "{{") == null);
        try testing.expect(std.mem.indexOf(u8, out.items, "ji") != null);
        try testing.expect(std.mem.indexOf(u8, out.items, "function zi") == null);
    }
}

test "rejects unsafe prefixes" {
    const cases = [_][]const []const u8{ &.{"sh"}, &.{ "bash", "--cmd" }, &.{ "zsh", "--cmd", "cd" }, &.{ "fish", "--cmd", "x; echo unsafe" } };
    for (cases) |args| {
        var out: std.ArrayList(u8) = .empty;
        try testing.expectError(error.Failed, init(args, &out));
    }
}
