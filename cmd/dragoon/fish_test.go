package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestFish(t *testing.T) {
	fish, home, env := shellEnv(t, "fish")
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
	fish, home, env := shellEnv(t, "fish")
	cmd := exec.Command(fish, "--interactive", "--init-command", `
set -g fish_greeting
function fish_prompt; echo "READY:$PWD>"; end
dragoon init fish | source
dragoon add "$HOME/work/api" "$HOME/work/api" "$HOME/play ground/api"
`)
	cmd.Dir, cmd.Env = home, env
	send, wait, prompt := startShell(t, cmd, home)
	prompt("")
	send("di api\r")
	wait("Enter jump")
	// While the picker waits, another shell must be able to record a visit.
	other := exec.Command(home+"/bin/dragoon", "add", home+"/work")
	other.Env = env
	if out, err := other.CombinedOutput(); err != nil {
		t.Fatalf("concurrent add: %v %s", err, out)
	}
	send("play\r")
	prompt("/play ground/api")
	send("zi api\r")
	wait("Enter jump")
	send("\x1b")
	prompt("/play ground/api")
	send("d api \t")
	wait("Enter jump")
	send("\r")
	prompt("/work/api")
	send("dragoon edit\r")
	wait("Esc done")
	send("play\x04\x1b")
	prompt("/work/api")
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
