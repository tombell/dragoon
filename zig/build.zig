const std = @import("std");

pub fn build(b: *std.Build) void {
    const target = b.standardTargetOptions(.{});
    const optimize = b.standardOptimizeOption(.{ .preferred_optimize_mode = .ReleaseFast });

    const root = b.createModule(.{
        .root_source_file = b.path("src/main.zig"),
        .target = target,
        .optimize = optimize,
        .link_libc = true,
    });
    // Share the Go build's shell templates.
    for ([_][]const u8{ "init.fish", "init.sh", "init.bash", "init.zsh" }) |name| {
        root.addAnonymousImport(name, .{ .root_source_file = b.path(b.fmt("../internal/shell/{s}", .{name})) });
    }

    const exe = b.addExecutable(.{ .name = "dragoon", .root_module = root });
    b.installArtifact(exe);

    const tests = b.addTest(.{ .root_module = root });
    const test_step = b.step("test", "Run unit tests");
    test_step.dependOn(&b.addRunArtifact(tests).step);

    const bench = b.addExecutable(.{
        .name = "bench-filter",
        .root_module = b.createModule(.{
            .root_source_file = b.path("src/bench_filter.zig"),
            .target = target,
            .optimize = .ReleaseFast,
            .link_libc = true,
        }),
    });
    const bench_step = b.step("bench", "Run the picker filter benchmark");
    bench_step.dependOn(&b.addRunArtifact(bench).step);
}
