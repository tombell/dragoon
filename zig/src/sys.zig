//! A thin layer over libc. Zig 0.17 routes standard I/O through `std.Io`,
//! which needs runtime setup. Calling libc keeps startup comparable with the
//! Go and Rust builds and keeps every system call visible.

const std = @import("std");
const builtin = @import("builtin");
const c = std.c;

pub const Error = error{ Failed, Cancelled, OutOfMemory };

/// The diagnostic for the most recent `error.Failed`.
var message_buf: [4096]u8 = undefined;
pub var message: []const u8 = "";

pub fn fail(comptime fmt: []const u8, args: anytype) Error {
    message = std.fmt.bufPrint(&message_buf, fmt, args) catch message_buf[0..];
    return error.Failed;
}

extern "c" fn strerror(errnum: c_int) [*:0]const u8;
extern "c" fn snprintf(buf: [*]u8, size: usize, fmt: [*:0]const u8, ...) c_int;
extern "c" fn cfmakeraw(t: *c.termios) void;

pub fn errnoText() []const u8 {
    return std.mem.span(strerror(c._errno().*));
}

fn errnoIs(code: c.E) bool {
    return c._errno().* == @backingInt(code);
}

pub const gpa = std.heap.c_allocator;

pub fn dupeZ(text: []const u8) Error![:0]u8 {
    return gpa.dupeSentinel(u8, text, 0);
}

/// Format a score like C's `%*.1f`, which rounds ties like Go and Rust.
pub fn formatScore(buf: []u8, width: c_int, score: f64) []const u8 {
    const n = snprintf(buf.ptr, buf.len, "%*.1f", width, score);
    return buf[0..@min(buf.len - 1, @as(usize, @intCast(@max(n, 0))))];
}

pub fn getenv(name: [:0]const u8) ?[]const u8 {
    const value = c.getenv(name.ptr) orelse return null;
    return std.mem.span(value);
}

pub fn nowNanos() i128 {
    var ts: c.timespec = undefined;
    _ = c.clock_gettime(c.CLOCK.REALTIME, &ts);
    return @as(i128, ts.sec) * std.time.ns_per_s + ts.nsec;
}

pub fn sleepMillis(ms: u32) void {
    const ts: c.timespec = .{ .sec = @intCast(ms / 1000), .nsec = @intCast((ms % 1000) * std.time.ns_per_ms) };
    _ = c.nanosleep(&ts, null);
}

pub fn writeAll(fd: c.fd_t, bytes: []const u8) Error!void {
    var rest = bytes;
    while (rest.len > 0) {
        const n = c.write(fd, rest.ptr, rest.len);
        if (n < 0) {
            if (errnoIs(.INTR)) continue;
            return fail("write: {s}", .{errnoText()});
        }
        rest = rest[@intCast(n)..];
    }
}

pub fn close(fd: c.fd_t) void {
    _ = c.close(fd);
}

pub const OpenMode = enum { read, write_create, write_truncate, read_write };

/// Returns null when the file does not exist and `missing_ok` is set.
pub fn open(path: [:0]const u8, mode: OpenMode, missing_ok: bool) Error!?c.fd_t {
    const flags: c.O = switch (mode) {
        .read => .{ .ACCMODE = .RDONLY, .CLOEXEC = true },
        .write_create => .{ .ACCMODE = .WRONLY, .CREAT = true, .CLOEXEC = true },
        .write_truncate => .{ .ACCMODE = .WRONLY, .CREAT = true, .TRUNC = true, .CLOEXEC = true },
        .read_write => .{ .ACCMODE = .RDWR, .CLOEXEC = true },
    };
    while (true) {
        const fd = c.open(path.ptr, flags, @as(c.mode_t, 0o600));
        if (fd >= 0) return fd;
        if (errnoIs(.INTR)) continue;
        if (missing_ok and errnoIs(.NOENT)) return null;
        return fail("open {s}: {s}", .{ path, errnoText() });
    }
}

/// Read a whole file, or return null when it does not exist.
pub fn readFile(path: [:0]const u8) Error!?[]u8 {
    const fd = try open(path, .read, true) orelse return null;
    defer close(fd);
    var out: std.ArrayList(u8) = .empty;
    errdefer out.deinit(gpa);
    while (true) {
        try out.ensureUnusedCapacity(gpa, 64 * 1024);
        const spare = out.unusedCapacitySlice();
        const n = c.read(fd, spare.ptr, spare.len);
        if (n < 0) {
            if (errnoIs(.INTR)) continue;
            return fail("read {s}: {s}", .{ path, errnoText() });
        }
        if (n == 0) return try out.toOwnedSlice(gpa);
        out.items.len += @intCast(n);
    }
}

/// Flush file data to stable storage. macOS needs F_FULLFSYNC for that,
/// which is also what Go's File.Sync and Rust's sync_data use there.
pub fn syncData(fd: c.fd_t, what: []const u8) Error!void {
    const rc = if (builtin.os.tag.isDarwin()) c.fcntl(fd, c.F.FULLFSYNC) else c.fdatasync(fd);
    if (rc != 0) return fail("sync {s}: {s}", .{ what, errnoText() });
}

pub fn rename(from: [:0]const u8, to: [:0]const u8) Error!void {
    if (c.rename(from.ptr, to.ptr) != 0) return fail("rename {s}: {s}", .{ to, errnoText() });
}

/// Create a directory and its parents with mode 0700.
pub fn mkdirAll(path: []const u8) Error!void {
    const buf = try dupeZ(path);
    defer gpa.free(buf);
    var i: usize = 1;
    while (i <= buf.len) : (i += 1) {
        if (i < buf.len and buf[i] != '/') continue;
        const saved = buf[i];
        buf[i] = 0;
        defer buf[i] = saved;
        if (c.mkdir(buf.ptr, 0o700) != 0 and !errnoIs(.EXIST)) {
            return fail("mkdir {s}: {s}", .{ buf[0..i], errnoText() });
        }
    }
}

/// Take an exclusive lock, polling until the deadline like bbolt's open timeout.
pub fn lockExclusive(fd: c.fd_t, timeout_ms: u32, poll_ms: u32) Error!void {
    var waited: u32 = 0;
    while (c.flock(fd, c.LOCK.EX | c.LOCK.NB) != 0) {
        if (!errnoIs(.AGAIN) and !errnoIs(.INTR)) return fail("lock history: {s}", .{errnoText()});
        if (waited >= timeout_ms) return fail("timed out waiting for the history lock", .{});
        sleepMillis(poll_ms);
        waited += poll_ms;
    }
}

pub const FileId = struct { dev: u64, ino: u64, dir: bool };

/// stat(2). Linux libc stat layouts vary by architecture, so use statx there.
pub fn stat(path: [:0]const u8) ?FileId {
    if (builtin.os.tag == .linux) {
        const linux = std.os.linux;
        var st: linux.Statx = undefined;
        const mask: linux.STATX = .{ .TYPE = true, .INO = true };
        if (statx(linux.AT.FDCWD, path.ptr, 0, mask, &st) != 0) return null;
        const dev = (@as(u64, st.dev_major) << 32) | st.dev_minor;
        return .{ .dev = dev, .ino = st.ino, .dir = st.mode & linux.S.IFMT == linux.S.IFDIR };
    }
    var st: c.Stat = undefined;
    if (c.stat(path.ptr, &st) != 0) return null;
    return .{ .dev = @bitCast(@as(i64, st.dev)), .ino = st.ino, .dir = st.mode & c.S.IFMT == c.S.IFDIR };
}

extern "c" fn statx(dirfd: c_int, path: [*:0]const u8, flags: c_int, mask: std.os.linux.STATX, buf: *std.os.linux.Statx) c_int;

pub fn isDir(path: []const u8) bool {
    var buf: [std.fs.max_path_bytes + 1]u8 = undefined;
    if (path.len >= buf.len) return false;
    @memcpy(buf[0..path.len], path);
    buf[path.len] = 0;
    const id = stat(buf[0..path.len :0]) orelse return false;
    return id.dir;
}

pub fn getcwd() Error![]u8 {
    var buf: [std.fs.max_path_bytes]u8 = undefined;
    const ptr = c.getcwd(&buf, buf.len) orelse return fail("getwd: {s}", .{errnoText()});
    return gpa.dupe(u8, std.mem.span(@as([*:0]u8, @ptrCast(ptr))));
}

pub fn realpath(path: []const u8) ?[]u8 {
    const z = dupeZ(path) catch return null;
    defer gpa.free(z);
    var buf: [std.fs.max_path_bytes]u8 = undefined;
    const resolved = c.realpath(z.ptr, &buf) orelse return null;
    return gpa.dupe(u8, std.mem.span(resolved)) catch null;
}

// Terminal access for the picker.

pub const Terminal = struct {
    fd: c.fd_t,
    saved: c.termios,

    pub fn open() Error!Terminal {
        const fd = c.open("/dev/tty", .{ .ACCMODE = .RDWR, .CLOEXEC = true });
        if (fd < 0) return fail("open controlling terminal: {s}", .{errnoText()});
        errdefer close(fd);
        var saved: c.termios = undefined;
        if (c.tcgetattr(fd, &saved) != 0) return fail("terminal attributes: {s}", .{errnoText()});
        var raw = saved;
        cfmakeraw(&raw);
        if (c.tcsetattr(fd, .NOW, &raw) != 0) return fail("raw mode: {s}", .{errnoText()});
        return .{ .fd = fd, .saved = saved };
    }

    pub fn restore(t: *Terminal) void {
        _ = c.tcsetattr(t.fd, .NOW, &t.saved);
        close(t.fd);
    }

    pub fn size(t: Terminal) Error![2]usize {
        var ws: std.posix.winsize = undefined;
        if (c.ioctl(t.fd, c.T.IOCGWINSZ, &ws) != 0) return fail("terminal size: {s}", .{errnoText()});
        return .{ ws.col, ws.row };
    }
};

/// Signals arrive through a self-pipe so poll(2) can wait on input and
/// signals together without races.
pub const SignalPipe = struct {
    var write_fd: c.fd_t = -1;
    read_fd: c.fd_t,

    fn handler(sig: c.SIG) callconv(.c) void {
        const byte: u8 = @truncate(@as(u32, @bitCast(@backingInt(sig))));
        const saved = c._errno().*;
        _ = c.write(write_fd, @ptrCast(&byte), 1);
        c._errno().* = saved;
    }

    pub fn install() Error!SignalPipe {
        var fds: [2]c.fd_t = undefined;
        if (c.pipe(&fds) != 0) return fail("pipe: {s}", .{errnoText()});
        for (fds) |fd| {
            const flags = c.fcntl(fd, c.F.GETFL);
            _ = c.fcntl(fd, c.F.SETFL, flags | @as(c_int, @bitCast(c.O{ .NONBLOCK = true })));
        }
        write_fd = fds[1];
        const action: c.Sigaction = .{
            .handler = .{ .handler = handler },
            .mask = std.posix.sigemptyset(),
            .flags = 0,
        };
        for ([_]c.SIG{ .INT, .HUP, .TERM, .WINCH }) |sig| std.posix.sigaction(sig, &action, null);
        return .{ .read_fd = fds[0] };
    }

    /// Return the pending signals: cancel for INT, HUP and TERM, resize for WINCH.
    pub fn drain(p: SignalPipe) struct { cancel: bool, resize: bool } {
        var out: @TypeOf(p.drain()) = .{ .cancel = false, .resize = false };
        var buf: [64]u8 = undefined;
        while (true) {
            const n = c.read(p.read_fd, &buf, buf.len);
            if (n <= 0) return out;
            for (buf[0..@intCast(n)]) |b| {
                if (b == @as(u8, @truncate(@as(u32, @bitCast(@backingInt(c.SIG.WINCH)))))) out.resize = true else out.cancel = true;
            }
        }
    }
};

/// A 1024-bit descriptor set. Both macOS and glibc lay it out as words of
/// little-endian bits on the supported targets.
const FdSet = extern struct {
    bits: [1024 / 32]u32 = @splat(0),

    fn set(fs: *FdSet, fd: c.fd_t) void {
        const n: usize = @intCast(fd);
        fs.bits[n / 32] |= @as(u32, 1) << @intCast(n % 32);
    }

    fn isSet(fs: FdSet, fd: c.fd_t) bool {
        const n: usize = @intCast(fd);
        return fs.bits[n / 32] & (@as(u32, 1) << @intCast(n % 32)) != 0;
    }
};

extern "c" fn select(nfds: c_int, readfds: ?*FdSet, writefds: ?*FdSet, errorfds: ?*FdSet, timeout: ?*anyopaque) c_int;

/// Wait until either descriptor is readable. Returns which ones are. This
/// uses select(2) because macOS poll(2) does not wake for terminal devices.
pub fn waitReadable(a: c.fd_t, b: c.fd_t) Error![2]bool {
    while (true) {
        var fds: FdSet = .{};
        fds.set(a);
        fds.set(b);
        const n = select(@max(a, b) + 1, &fds, null, null, null);
        if (n >= 0) return .{ fds.isSet(a), fds.isSet(b) };
        if (!errnoIs(.INTR)) return fail("select: {s}", .{errnoText()});
    }
}

pub fn read(fd: c.fd_t, buf: []u8) Error!usize {
    while (true) {
        const n = c.read(fd, buf.ptr, buf.len);
        if (n >= 0) return @intCast(n);
        if (!errnoIs(.INTR) and !errnoIs(.AGAIN)) return fail("read terminal: {s}", .{errnoText()});
        if (errnoIs(.AGAIN)) return 0;
    }
}
