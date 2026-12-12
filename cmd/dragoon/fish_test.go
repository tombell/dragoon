package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestFish(t *testing.T) {
	fish, cli := shellEnv(t, "fish")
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
		{"paths", `
dragoon init fish | source
set -l special "café's * \$(touch unexpected)"
mkdir -- -dash "$special" edit
d -- -dash; and test "$PWD" = "$HOME/-dash"; or exit 22
d -; and test "$PWD" = "$HOME"; or exit 23
dragoon -- edit; and test "$PWD" = "$HOME/edit"; or exit 24
dragoon add "$HOME/$special"; or exit 25
z café; and test "$PWD" = "$HOME/$special"; or exit 26
d edit; and test "$PWD" = "$HOME/edit"; or exit 27
`, false},
		{"custom prefix alongside zoxide", `
function z; echo old-z; end
function zi; echo old-zi; end
dragoon init fish --cmd d | source
test (z) = old-z; and test (zi) = old-zi; or exit 28
functions -q d di
`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"-c", tc.script}
			if tc.private {
				args = append([]string{"--private"}, args...)
			}
			cmd := exec.Command(fish, args...)
			cmd.Dir, cmd.Env = cli.home, cli.env
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		})
	}
}

func TestInteractiveFish(t *testing.T) {
	fish, cli := shellEnv(t, "fish")
	cmd := exec.Command(fish, "--interactive", "--init-command", `
set -g fish_greeting
function fish_prompt; echo "READY:$PWD>"; end
function report_line
    printf 'BUFFER[%s][%s][%s]\n' (commandline | string collect) (commandline --cursor) "$PWD"
    commandline -f repaint
end
bind \cg report_line
dragoon init fish | source
dragoon add "$HOME/work/api" "$HOME/work/api" "$HOME/play ground/api"
`)
	cmd.Dir, cmd.Env = cli.home, cli.env
	home := cli.home
	send, wait, prompt := startShell(t, cmd, home)
	prompt("")
	send("di api\r")
	wait("Enter jump")
	// While the picker waits, another shell must be able to record a visit.
	cli.run(t, "add", home+"/work")
	send("play\r")
	prompt("/play ground/api")
	send("zi api\r")
	wait("Enter jump")
	send("\x1b")
	prompt("/play ground/api")
	send("dragoon -i api\r")
	wait("Enter jump")
	send("\x03")
	prompt("/play ground/api")
	send("echo status=$status\r")
	wait("status=130")
	prompt("/play ground/api")

	// Inspect the actual buffer and cursor after cancelling Space-Tab.
	send("d work api \t")
	wait("Enter jump")
	send("\x1b")
	wait("\x1b[?1049l")
	send("\x07")
	wait("BUFFER[d work api ][11][" + home + "/play ground/api]")
	send("\x15") // Ctrl-U clears the preserved line.
	send("d api \t")
	wait("Enter jump")
	send("\r")
	prompt("/work/api")
	// Complete a literal directory containing spaces, a quote and Fish syntax.
	const literal = "/café's * $(touch unexpected)"
	if err := os.Mkdir(home+literal, 0700); err != nil {
		t.Fatal(err)
	}
	cli.run(t, "add", home+literal)
	send("z café \t")
	wait("Enter jump")
	send("\r")
	prompt(literal)
	send("d -\r")
	prompt("/work/api")

	send("dragoon edit\r")
	wait("Esc done")
	send("play\x04\x1b")
	prompt("/work/api")
	out := cli.run(t, "query", "-l")
	if strings.Contains(out, "play ground") || !strings.Contains(out, home+"/work\n") {
		t.Fatalf("history after edit: %q", out)
	}
	if _, err := os.Stat(home + "/play ground/api"); err != nil {
		t.Fatal(err)
	}
}
