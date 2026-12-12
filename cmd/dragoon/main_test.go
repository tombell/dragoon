package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestQueryCLI(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DRAGOON_DATA_DIR", filepath.Join(root, "history"))
	t.Setenv("DRAGOON_EXCLUDE_DIRS", filepath.Join(root, "skip*"))
	t.Setenv("DRAGOON_RESOLVE_SYMLINKS", "0")
	first := filepath.Join(root, "play ground", "-api")
	second := filepath.Join(root, "work", "-api")
	skip := filepath.Join(root, "skip-this")
	for _, dir := range []string{first, second, skip} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		err := run(args, &out)
		if err != nil || out.String() != want {
			t.Fatalf("%q returned %q, %v, want %q", args, out.String(), err, want)
		}
	}
	check("", "query", "-l")
	check("", "add", "--", first, second, second, skip)
	check("   8.0 "+second+"\n   4.0 "+first+"\n", "query", "-ls")
	check(first+"\n", "query", "--exclude", second, "--", "-api")
	check(first+"\n", "query", "--base-dir", filepath.Dir(first))
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	check(first+"\n", "query", "api")
	check(second+"\n", "query", "--all", "api")
	check("", "remove", second, first)
	check("", "query", "-la")
	for _, args := range [][]string{
		{"query", "absent"}, {"query", "-li"}, {"query", "--unknown"}, {"add", ""},
		{"init"}, {"init", "sh"}, {"init", "bash", "--cmd"}, {"init", "zsh", "--cmd", "cd"},
		{"init", "fish", "--cmd", "x; echo unsafe"}, {"init", "bash", "--cmd", "x; echo unsafe"},
	} {
		var out bytes.Buffer
		if err := run(args, &out); err == nil || out.Len() != 0 {
			t.Errorf("%q returned %q, %v", args, out.String(), err)
		}
	}
}

func TestSymlinkResolution(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DRAGOON_DATA_DIR", filepath.Join(root, "db"))
	t.Setenv("DRAGOON_RESOLVE_SYMLINKS", "1")
	t.Setenv("DRAGOON_EXCLUDE_DIRS", "")
	link := filepath.Join(root, "link")
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, args := range [][]string{{"add", link}, {"query", "--base-dir", link}, {"query", "--exclude", link, "-l"}} {
		if err := run(args, &out); err != nil {
			t.Fatal(err)
		}
	}
	if got := out.String(); got != target+"\n" {
		t.Fatalf("resolved path %q", got)
	}
}
