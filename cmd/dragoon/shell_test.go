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

func shellEnv(t *testing.T, name string) (string, string, []string) {
	t.Helper()
	shell, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed", name)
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
	return shell, home, []string{"HOME=" + home, "PATH=" + home + "/bin:/usr/bin:/bin", "TERM=xterm-256color", "LANG=en_US.UTF-8", "DRAGOON_DATA_DIR=" + home + "/data", "XDG_CONFIG_HOME=" + home + "/config", "XDG_DATA_HOME=" + home + "/share"}
}

func startShell(t *testing.T, cmd *exec.Cmd, home string) (send, wait, prompt func(string)) {
	t.Helper()
	term, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 20, Cols: 140})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close(); cmd.Process.Kill(); cmd.Wait() })
	chunks := make(chan string, 64)
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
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
	wait = func(want string) {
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
	send = func(line string) {
		t.Helper()
		if _, err := io.WriteString(term, line); err != nil {
			t.Fatal(err)
		}
	}
	prompt = func(dir string) {
		t.Helper()
		wait("READY:" + home + dir + ">")
	}
	return send, wait, prompt
}

func TestInteractiveShells(t *testing.T) {
	for _, name := range []string{"bash", "zsh"} {
		t.Run(name, func(t *testing.T) {
			shell, home, env := shellEnv(t, name)
			args := []string{"--norc", "--noprofile", "-i"}
			setup := "PROMPT_COMMAND='echo HOOK'\n"
			if name == "zsh" {
				args = []string{"-f", "-i"}
				setup = `autoload -Uz compinit
compinit -i -D
setopt promptsubst
chpwd() { echo HOOK; }
`
			}
			setup += fmt.Sprintf(`eval "$(dragoon init %[1]s)"
eval "$(dragoon init %[1]s)"
PS1='READY:$PWD>'
`, name)
			if err := os.WriteFile(home+"/setup", []byte(setup), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(shell, args...)
			cmd.Dir, cmd.Env = home, env
			send, wait, prompt := startShell(t, cmd, home)
			send("source ./setup\r")
			prompt("")
			send("cd work/api\r")
			wait("HOOK")
			prompt("/work/api")
			send("true\r")
			prompt("/work/api")
			send("d\r")
			prompt("")
			send("d -- 'play ground/api'\r")
			prompt("/play ground/api")
			send("d\r")
			prompt("")
			send("dragoon query -ls\r")
			wait("4.0 " + home + "/play ground/api")
			wait("4.0 " + home + "/work/api")
			prompt("")
			send("d wor\t\r")
			prompt("/work")
			send("d work api\r")
			prompt("/work/api")
			send("z api \t")
			wait("Enter jump")
			send("\r")
			wait("-- ")
			send("\r")
			prompt("/play ground/api")
			send("dragoon -\r")
			prompt("/work/api")
			// Cancelling completion leaves the original command ready to run.
			send("d play api \t")
			wait("Enter jump")
			send("\x1b")
			wait("\x1b[?1049l")
			send("\r")
			prompt("/play ground/api")
			send("dragoon -\r")
			prompt("/work/api")
			send("di api\r")
			wait("Enter jump")
			send("play\r")
			prompt("/play ground/api")
			send("zi api\r")
			wait("Enter jump")
			send("\x1b")
			prompt("/play ground/api")
			send("echo status=$?\r")
			wait("status=130")
			prompt("/play ground/api")
		})
	}
}

func TestShellInit(t *testing.T) {
	for _, name := range []string{"bash", "zsh"} {
		t.Run(name, func(t *testing.T) {
			shell, home, env := shellEnv(t, name)
			run := func(script string) {
				t.Helper()
				cmd := exec.Command(shell, "-ec", script, name)
				cmd.Dir, cmd.Env = home, env
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s\n%s", err, script, out)
				}
			}
			run(`
z() { echo existing; }
alias zi='echo old'
eval "$(dragoon init "$0")"
eval "$(dragoon init "$0")"
[[ $(z) == existing ]]
alias zi >/dev/null
if typeset -f zi >/dev/null; then exit 1; fi
typeset -f d di >/dev/null
`)
			run(`
eval "$(dragoon init "$0" --cmd jump)"
typeset -f jump jumpi >/dev/null
if typeset -f d >/dev/null || typeset -f z >/dev/null; then exit 1; fi
mkdir -p -- "-dash" "edit" "other/work" "café's * \$(touch unexpected)"
CDPATH="$HOME/other"
jump work
[[ $PWD == "$HOME/work" ]]
jump
jump -- -dash
[[ $PWD == "$HOME/-dash" ]]
jump
dragoon -- edit
[[ $PWD == "$HOME/edit" ]]
dragoon
dragoon add "$HOME/café's * \$(touch unexpected)"
jump café
[[ $PWD == "$HOME/café's * \$(touch unexpected)" ]]
if jump missing; then exit 1; fi
[[ $PWD == "$HOME/café's * \$(touch unexpected)" ]]
dragoon --version
`)
			if name == "bash" {
				run(`
PROMPT_COMMAND=('echo first' 'echo second')
eval "$(dragoon init bash)"
eval "$(dragoon init bash)"
[[ ${#PROMPT_COMMAND[@]} == 3 ]]
[[ ${PROMPT_COMMAND[0]} == "echo first" && ${PROMPT_COMMAND[1]} == "echo second" ]]
cd "$HOME/work/api"
"${PROMPT_COMMAND[2]}"
"${PROMPT_COMMAND[2]}"
[[ $(dragoon query -s api) == "   4.0 $HOME/work/api" ]]
`)
			}
		})
	}
}
