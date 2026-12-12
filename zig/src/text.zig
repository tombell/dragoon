//! Unicode helpers without tables from a library: case folding, display
//! width and grapheme clusters. They cover what paths usually contain rather
//! than all of Unicode. See the README for the limits.

const std = @import("std");

pub fn decode(s: []const u8) struct { cp: u21, len: usize } {
    const len = std.unicode.utf8ByteSequenceLength(s[0]) catch return .{ .cp = 0xFFFD, .len = 1 };
    if (len > s.len) return .{ .cp = 0xFFFD, .len = 1 };
    const cp = std.unicode.utf8Decode(s[0..len]) catch return .{ .cp = 0xFFFD, .len = 1 };
    return .{ .cp = cp, .len = len };
}

/// Simple lowercase mapping for ASCII, Latin-1, Latin Extended-A, Greek and
/// Cyrillic. Each mapping keeps the UTF-8 length.
pub fn lowerRune(cp: u21) u21 {
    return switch (cp) {
        'A'...'Z' => cp + 32,
        0xC0...0xD6, 0xD8...0xDE => cp + 32,
        0x100...0x137, 0x14A...0x177 => cp | 1,
        0x139...0x148, 0x179...0x17E => if (cp & 1 == 1) cp + 1 else cp,
        0x391...0x3A1, 0x3A3...0x3AB => cp + 32,
        0x400...0x40F => cp + 80,
        0x410...0x42F => cp + 32,
        else => cp,
    };
}

/// Lowercase into a new buffer of the same length. Every mapping above keeps
/// the UTF-8 length, and invalid bytes are copied unchanged.
pub fn lower(gpa: std.mem.Allocator, s: []const u8) ![]u8 {
    const out = try gpa.alloc(u8, s.len);
    var i: usize = 0;
    while (i < s.len) {
        if (s[i] < 0x80) {
            out[i] = std.ascii.toLower(s[i]);
            i += 1;
            continue;
        }
        const r = decode(s[i..]);
        if (r.cp == 0xFFFD and r.len == 1) {
            out[i] = s[i];
        } else {
            _ = std.unicode.utf8Encode(lowerRune(r.cp), out[i..][0..r.len]) catch unreachable;
        }
        i += r.len;
    }
    return out;
}

pub fn isControl(cp: u21) bool {
    return cp < 0x20 or (cp >= 0x7F and cp < 0xA0);
}

pub fn isSpace(cp: u21) bool {
    return switch (cp) {
        ' ', '\t', '\n', 0x0B, 0x0C, '\r', 0x85, 0xA0, 0x1680, 0x2000...0x200A, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000 => true,
        else => false,
    };
}

fn zeroWidth(cp: u21) bool {
    return switch (cp) {
        0x0300...0x036F, 0x0483...0x0489, 0x0591...0x05BD, 0x0610...0x061A, 0x064B...0x065F, 0x0E31, 0x0E34...0x0E3A, 0x1AB0...0x1AFF, 0x1DC0...0x1DFF, 0x200B...0x200F, 0x20D0...0x20FF, 0xFE00...0xFE0F, 0xFE20...0xFE2F, 0x1F3FB...0x1F3FF, 0xE0000...0xE0FFF => true,
        else => false,
    };
}

fn wide(cp: u21) bool {
    return switch (cp) {
        0x1100...0x115F, 0x231A, 0x231B, 0x2329, 0x232A, 0x23E9...0x23EC, 0x2E80...0x303E, 0x3041...0x33FF, 0x3400...0x4DBF, 0x4E00...0x9FFF, 0xA000...0xA4CF, 0xA960...0xA97F, 0xAC00...0xD7A3, 0xF900...0xFAFF, 0xFE10...0xFE19, 0xFE30...0xFE6F, 0xFF00...0xFF60, 0xFFE0...0xFFE6, 0x1F300...0x1F64F, 0x1F680...0x1F6FF, 0x1F900...0x1F9FF, 0x20000...0x2FFFD, 0x30000...0x3FFFD => true,
        else => false,
    };
}

pub fn runeWidth(cp: u21) usize {
    if (zeroWidth(cp) or isControl(cp)) return 0;
    return if (wide(cp)) 2 else 1;
}

/// Grapheme clusters: a base character with the marks, variation selectors
/// and zero-width-joiner sequences that follow it.
pub const Graphemes = struct {
    s: []const u8,
    i: usize = 0,

    pub const Cluster = struct { start: usize, end: usize, width: usize };

    pub fn next(g: *Graphemes) ?Cluster {
        if (g.i >= g.s.len) return null;
        const start = g.i;
        const first = decode(g.s[g.i..]);
        g.i += first.len;
        var joined = false;
        while (g.i < g.s.len) {
            const r = decode(g.s[g.i..]);
            if (joined or zeroWidth(r.cp)) {
                joined = r.cp == 0x200D;
                g.i += r.len;
            } else break;
        }
        return .{ .start = start, .end = g.i, .width = runeWidth(first.cp) };
    }
};

pub fn width(s: []const u8) usize {
    var g: Graphemes = .{ .s = s };
    var w: usize = 0;
    while (g.next()) |cluster| w += cluster.width;
    return w;
}

test "lowercase keeps UTF-8 length" {
    const got = try lower(std.testing.allocator, "/Work/ÉCOLE/ΑΘΗΝΑ/Москва");
    defer std.testing.allocator.free(got);
    try std.testing.expectEqualStrings("/work/école/αθηνα/москва", got);
}

test "width counts wide characters and joins marks" {
    try std.testing.expectEqual(@as(usize, 6), width("日本語"));
    try std.testing.expectEqual(@as(usize, 1), width("e\u{301}"));
}
