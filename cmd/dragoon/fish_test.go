package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

func fishEnv(t *testing.T) (string, string, []string) {
	t.Helper()
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("Fish is not installed")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"work/api", "play ground/api", "bin"} {
		if err := os.MkdirAll(filepath.Join(home, rel), 0700); err != nil {
			t.Fatal(err)
		}
	}
	build := exec.Command("go", "build", "-o", home+"/bin/dragoon", ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, name := range []string{"fzf", "zoxide"} {
		if err := os.WriteFile(home+"/bin/"+name, []byte("#!/bin/sh\necho called >> \"$HOME/unexpected\"\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if _, err := os.Stat(home + "/unexpected"); !os.IsNotExist(err) {
			t.Error("external selector or zoxide invoked")
		}
	})
	return fish, home, []string{"HOME=" + home, "PATH=" + home + "/bin:/usr/bin:/bin", "TERM=xterm-256color", "LANG=en_US.UTF-8", "DRAGOON_DATA_DIR=" + home + "/data", "XDG_CONFIG_HOME=" + home + "/config", "XDG_DATA_HOME=" + home + "/share"}
}

func TestFish(t *testing.T) {
	fish, home, env := fishEnv(t)
	for _, tc := range []struct {
		name, script string
		private      bool
	}{
		{"jumps", `
dragoon init fish | source
dragoon init fish | source
cd "$HOME/work/api"
cd "$HOME/play ground/api"
cd "$HOME/work/api"
cd "$HOME"
test (string trim -- (dragoon query -s api)) = "8.0 $HOME/work/api"; or exit 11
d api; and test "$PWD" = "$HOME/work/api"; or exit 12
z play api; and test "$PWD" = "$HOME/play ground/api"; or exit 13
dragoon -; and test "$PWD" = "$HOME/work/api"; or exit 14
d absent; and exit 15
test "$PWD" = "$HOME/work/api"; or exit 16
dragoon; and test "$PWD" = "$HOME"; or exit 17
dragoon work api; and test "$PWD" = "$HOME/work/api"; or exit 18
`, false},
		{"private", `
dragoon init fish | source
cd "$HOME/play ground"
test (count (dragoon query -l ground)) -eq 0
`, true},
		{"coexist", `
function z; echo existing; end
abbr --add zi 'echo old'
dragoon init fish | source
test (z) = existing; or exit 19
functions -q zi; and exit 20
functions -q d di
`, false},
		{"prefix", `
dragoon init fish --cmd j | source
functions -q j ji; or exit 21
not functions -q d
`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"-c", tc.script}
			if tc.private {
				args = append([]string{"--private"}, args...)
			}
			cmd := exec.Command(fish, args...)
			cmd.Dir, cmd.Env = home, env
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		})
	}
}

func TestInteractiveFish(t *testing.T) {
	fish, home, env := fishEnv(t)
	cmd := exec.Command(fish, "--interactive", "--init-command", `
set -g fish_greeting
function fish_prompt; echo "READY:$PWD>"; end
dragoon init fish | source
dragoon add "$HOME/work/api" "$HOME/work/api" "$HOME/play ground/api"
`)
	cmd.Dir, cmd.Env = home, env
	term, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 20, Cols: 140})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { term.Close(); cmd.Process.Kill(); cmd.Wait() }()
	chunks := make(chan string, 64)
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer close(chunks)
		buf := make([]byte, 4096)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				select {
				case chunks <- string(buf[:n]):
				case <-done:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	var pending string
	wait := func(want string) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for !strings.Contains(pending, want) {
			select {
			case part, ok := <-chunks:
				if !ok {
					t.Fatalf("closed waiting for %q, saw %q", want, pending)
				}
				pending += part
				// Answer Fish's device attributes probe like an xterm.
				if strings.Contains(part, "\x1b[0c") {
					io.WriteString(term, "\x1b[?1;2c")
				}
			case <-timeout:
				t.Fatalf("timeout waiting for %q, saw %q", want, pending)
			}
		}
		_, pending, _ = strings.Cut(pending, want)
	}
	send := func(line string) {
		t.Helper()
		if _, err := io.WriteString(term, line); err != nil {
			t.Fatal(err)
		}
	}
	prompt := func(dir string) string { return fmt.Sprintf("READY:%s%s>", home, dir) }
	wait(prompt(""))
	send("di api\r")
	wait("Enter jump")
	// While the picker waits, another shell must be able to record a visit.
	other := exec.Command(home+"/bin/dragoon", "add", home+"/work")
	other.Env = env
	if out, err := other.CombinedOutput(); err != nil {
		t.Fatalf("concurrent add: %v %s", err, out)
	}
	send("play\r")
	wait(prompt("/play ground/api"))
	send("zi api\r")
	wait("Enter jump")
	send("\x1b")
	wait(prompt("/play ground/api"))
	send("d api \t")
	wait("Enter jump")
	send("\r")
	wait(prompt("/work/api"))
	send("dragoon edit\r")
	wait("Esc done")
	send("play\x04\x1b")
	wait(prompt("/work/api"))
	list := exec.Command(home+"/bin/dragoon", "query", "-l")
	list.Env = env
	out, err := list.Output()
	if err != nil || strings.Contains(string(out), "play ground") || !strings.Contains(string(out), home+"/work\n") {
		t.Fatalf("history after edit: %v %q", err, out)
	}
	if _, err := os.Stat(home + "/play ground/api"); err != nil {
		t.Fatal(err)
	}
}
