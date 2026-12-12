// Package shell emits functions that change the calling shell's directory.
package shell

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"regexp"
	"text/template"
)

//go:embed init.fish init.sh init.bash init.zsh
var scripts embed.FS

var identifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*$`)

func Init(args []string, out io.Writer) error {
	const usage = "usage: dragoon init {fish|bash|zsh} [--cmd PREFIX]"
	if len(args) == 0 {
		return errors.New(usage)
	}
	var files []string
	switch args[0] {
	case "fish":
		files = []string{"init.fish"}
	case "bash", "zsh":
		files = []string{"init." + args[0], "init.sh"}
	default:
		return errors.New(usage)
	}
	prefixes := []string{"d", "z"}
	if len(args) > 1 {
		if len(args) != 3 || args[1] != "--cmd" {
			return errors.New(usage)
		}
		name := args[2]
		if !identifier.MatchString(name) || name == "dragoon" || name == "cd" {
			return fmt.Errorf("invalid shortcut %q", name)
		}
		prefixes = []string{name}
	}
	t, err := template.ParseFS(scripts, files...)
	if err != nil {
		return err
	}
	return t.Execute(out, prefixes)
}
