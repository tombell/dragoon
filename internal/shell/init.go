// Package shell emits the Fish functions that can change the caller's directory.
package shell

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"regexp"
	"text/template"
)

//go:embed init.fish
var fish string

var identifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*$`)

func Init(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "fish" {
		return errors.New("usage: dragoon init fish [--cmd PREFIX]")
	}
	prefixes := []string{"d", "z"}
	if len(args) > 1 {
		if len(args) != 3 || args[1] != "--cmd" {
			return errors.New("usage: dragoon init fish [--cmd PREFIX]")
		}
		name := args[2]
		if !identifier.MatchString(name) || name == "dragoon" || name == "cd" {
			return fmt.Errorf("invalid shortcut %q", name)
		}
		prefixes = []string{name}
	}
	t, err := template.New("init.fish").Parse(fish)
	if err != nil {
		return err
	}
	return t.Execute(out, prefixes)
}
