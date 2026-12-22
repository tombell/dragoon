package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"
)

type testCLI struct {
	home string
	env  []string
}

// Standalone commands run with only Dragoon on PATH.
func newCLI(t *testing.T) testCLI {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"work/api", "play ground/api", "bin"} {
		if err := os.MkdirAll(filepath.Join(home, rel), 0700); err != nil {
			t.Fatal(err)
		}
	}
	installBinary(t, home+"/bin/dragoon", nil)
	env := []string{
		"HOME=" + home, "PATH=" + home + "/bin",
		"TERM=xterm-256color", "LANG=en_US.UTF-8",
		"DRAGOON_DATA_DIR=" + home + "/data",
		"XDG_CONFIG_HOME=" + home + "/config", "XDG_DATA_HOME=" + home + "/share",
	}
	return testCLI{home: home, env: env}
}

// DRAGOON_TEST_BIN runs the integration tests and benchmarks against another
// build of the CLI, such as the Rust port, instead of building this package.
func installBinary(tb testing.TB, dst string, env []string, flags ...string) {
	tb.Helper()
	if src := os.Getenv("DRAGOON_TEST_BIN"); src != "" {
		data, err := os.ReadFile(src)
		if err == nil {
			err = os.WriteFile(dst, data, 0700)
		}
		if err != nil {
			tb.Fatal(err)
		}
		return
	}
	build := exec.Command("go", append(append([]string{"build"}, flags...), "-o", dst, ".")...)
	build.Env = append(os.Environ(), env...)
	if out, err := build.CombinedOutput(); err != nil {
		tb.Fatalf("build: %v\n%s", err, out)
	}
}

func (cli testCLI) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, cli.home+"/bin/dragoon", args...)
	cmd.Env, cmd.Dir = cli.env, cli.home
	return cmd
}

func (cli testCLI) run(t *testing.T, args ...string) string {
	t.Helper()
	out, err := cli.command(t.Context(), args...).CombinedOutput()
	if err != nil {
		t.Fatalf("dragoon %q: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestConcurrentProcesses(t *testing.T) {
	cli := newCLI(t)
	const writers = 6
	path := cli.home + "/work/api"
	var ready sync.WaitGroup
	ready.Add(writers)
	start := make(chan struct{})
	results := make(chan error, writers)
	for range writers {
		go func() {
			cmd := cli.command(t.Context(), "add", path)
			ready.Done()
			<-start
			out, err := cmd.CombinedOutput()
			if err != nil {
				err = fmt.Errorf("add: %w: %s", err, out)
			}
			results <- err
		}()
	}
	ready.Wait()
	close(start)
	for range writers {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	want := fmt.Sprintf("%6.1f %s\n", float64(4*writers), path)
	if got := cli.run(t, "query", "-ls"); got != want {
		t.Fatalf("history after %d writes: got %q, want %q", writers, got, want)
	}
}

func terminalState(t *testing.T, tty *os.File) term.State {
	t.Helper()
	state, err := term.GetState(int(tty.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	return *state
}

// Inspect the master directly so a shell cannot mask broken terminal cleanup.
// On macOS the slave can no longer be queried after the session leader exits.
func (cli testCLI) interactive(t *testing.T, args []string, ready string, exit int, want string, act func(*os.Process, func(string))) {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { slave.Close(); master.Close() })
	if err := pty.Setsize(master, &pty.Winsize{Rows: 20, Cols: 140}); err != nil {
		t.Fatal(err)
	}
	before := terminalState(t, master)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := cli.command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	}()
	send, wait := driveTerminal(t, master)
	wait(ready)
	if terminalState(t, master) == before {
		t.Fatal("picker did not enter raw mode")
	}
	act(cmd.Process, send)
	wait("\x1b[?1049l") // xterm leaves the alternate screen
	err = cmd.Wait()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != exit || (exit == 0 && err != nil) {
		t.Fatalf("exit %v, want %d: %s", err, exit, stderr.String())
	}
	if after := terminalState(t, master); after != before {
		t.Errorf("terminal settings changed: before %+v, after %+v", before, after)
	}
	if stdout.String() != want || stderr.Len() != 0 {
		t.Fatalf("stdout %q, want %q; stderr %q", stdout.String(), want, stderr.String())
	}
}

func TestPickerTerminal(t *testing.T) {
	cli := newCLI(t)
	path := cli.home + "/play ground/api"
	cli.run(t, "add", path)
	for _, tc := range []struct {
		name, key string
		signal    os.Signal
		exit      int
		want      string
	}{
		{"accept", "\r", nil, 0, path + "\n"},
		{"escape", "\x1b", nil, 130, ""},
		{"ctrl-c", "\x03", nil, 130, ""},
		{"interrupt", "", syscall.SIGINT, 130, ""},
		{"terminate", "", syscall.SIGTERM, 130, ""},
		{"hangup", "", syscall.SIGHUP, 130, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli.interactive(t, []string{"query", "-i"}, "Enter jump", tc.exit, tc.want, func(p *os.Process, send func(string)) {
				if tc.signal != nil {
					if err := p.Signal(tc.signal); err != nil {
						t.Fatal(err)
					}
				} else {
					send(tc.key)
				}
			})
		})
	}
	t.Run("score", func(t *testing.T) {
		cli.interactive(t, []string{"query", "-is"}, "Enter jump", 0, "   4.0 "+path+"\n", func(_ *os.Process, send func(string)) {
			send("\r")
		})
	})
	t.Run("no terminal", func(t *testing.T) {
		cmd := cli.command(t.Context(), "query", "-i")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || len(out) != 0 || !bytes.Contains(stderr.Bytes(), []byte("controlling terminal")) {
			t.Fatalf("no terminal: %v, stdout %q, stderr %q", err, out, stderr.String())
		}
	})
}

func TestConcurrentEditor(t *testing.T) {
	cli := newCLI(t)
	path, other := cli.home+"/work/api", cli.home+"/play ground/api"
	cli.run(t, "add", path)
	cli.interactive(t, []string{"edit"}, "Esc done", 0, "", func(_ *os.Process, send func(string)) {
		cli.run(t, "add", path, other)
		send("\x17\x1b") // Ctrl-W increments the latest rank, then Escape exits.
	})
	if got, want := cli.run(t, "query", "-ls"), "  12.0 "+path+"\n   4.0 "+other+"\n"; got != want {
		t.Fatalf("concurrent visit lost: got %q, want %q", got, want)
	}
	cli.interactive(t, []string{"edit"}, "Esc done", 0, "", func(_ *os.Process, send func(string)) {
		cli.run(t, "remove", path)
		send("\x17\x1b")
	})
	if got, want := cli.run(t, "query", "-ls"), "   4.0 "+other+"\n"; got != want {
		t.Fatalf("stale edit: got %q, want %q", got, want)
	}
}

func TestImportAcrossProcesses(t *testing.T) {
	cli := newCLI(t)
	path := cli.home + "/play ground/api"
	file := cli.home + "/db.txt"
	// A fixed old timestamp exercises the oldest score multiplier (0.25).
	source := "1600000000\t0000010.00\t" + path + "\n"
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	cli.run(t, "import", "zoxide", file)
	if got, want := cli.run(t, "query", "-s"), "   2.5 "+path+"\n"; got != want {
		t.Fatalf("imported score: got %q, want %q", got, want)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != source {
		t.Fatalf("import source changed: %q, %v", got, err)
	}
}

func TestExportRoundTrip(t *testing.T) {
	cli := newCLI(t)
	if got := cli.run(t, "export"); got != "" {
		t.Fatalf("empty export: %q", got)
	}
	history := "1600000000\t0.30000000000000004\t/gone/a\ttab\n1700000000\t1234567\t/gone/école\n"
	file := cli.home + "/history.txt"
	if err := os.WriteFile(file, []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	cli.run(t, "import", "zoxide", file)
	if got := cli.run(t, "export"); got != history {
		t.Fatalf("export: got %q, want %q", got, history)
	}
}
