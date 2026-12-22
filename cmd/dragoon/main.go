// Dragoon remembers visited directories and prints paths for the shell to enter.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/tombell/dragoon/internal/picker"
	"github.com/tombell/dragoon/internal/search"
	"github.com/tombell/dragoon/internal/shell"
	"github.com/tombell/dragoon/internal/store"
)

const help = `Dragoon — jump to a directory

  dragoon init {fish|bash|zsh} [--cmd PREFIX]
  dragoon add [--] PATH...         Record visits
  dragoon remove [--] PATH...      Forget directories
  dragoon query [FLAGS] [--] [WORDS...]
  dragoon edit                     Manage history
  dragoon import zoxide FILE       Read a zoxide 0.11 db.txt into empty history
  dragoon export                   Print history in the format import reads

Query flags
  -i, --interactive    Pick a match
  -l, --list           Print all matches
  -s, --score          Include scores
  -a, --all            Include missing directories
      --base-dir DIR   Limit results to a subtree
      --exclude DIR    Skip a directory

Enable dragoon, d, di, z and zi in your shell
  Fish   dragoon init fish | source
  Bash   eval "$(dragoon init bash)"
  Zsh    eval "$(dragoon init zsh)"`

var version = "dev"

func main() {
	err := run(os.Args[1:], os.Stdout)
	if err == nil {
		return
	}
	if errors.Is(err, picker.ErrCancel) {
		os.Exit(130)
	}
	fmt.Fprintln(os.Stderr, "dragoon:", err)
	os.Exit(1)
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintln(out, help)
		return nil
	}
	cmd, args := args[0], args[1:]
	switch cmd {
	case "help", "-h", "--help":
		fmt.Fprintln(out, help)
		return nil
	case "--version", "-V":
		fmt.Fprintln(out, "dragoon", version)
		return nil
	case "init":
		return shell.Init(args, out)
	}
	db, err := store.Default()
	if err != nil {
		return err
	}
	switch cmd {
	case "add", "remove":
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		if len(args) == 0 {
			return fmt.Errorf("%s requires a directory", cmd)
		}
		paths, err := directories(args, cmd == "add")
		if err != nil {
			return err
		}
		if len(paths) == 0 {
			return nil
		}
		if cmd == "remove" {
			return db.Remove(paths)
		}
		return db.Visit(paths, time.Now())
	case "query":
		return query(db, args, out)
	case "edit":
		if len(args) != 0 {
			return errors.New("usage: dragoon edit")
		}
		return edit(db)
	case "import":
		if len(args) != 2 || args[0] != "zoxide" {
			return errors.New("usage: dragoon import zoxide FILE")
		}
		f, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		return db.ImportZoxide(f)
	case "export":
		if len(args) != 0 {
			return errors.New("usage: dragoon export")
		}
		return db.ExportZoxide(out)
	default:
		return fmt.Errorf("unknown command %q (for jumps, see shell setup in 'dragoon --help')", cmd)
	}
}

func directories(args []string, adding bool) ([]string, error) {
	home, _ := os.UserHomeDir()
	raw, custom := os.LookupEnv("DRAGOON_EXCLUDE_DIRS")
	patterns := filepath.SplitList(raw)
	var paths []string
outer:
	for _, arg := range args {
		if arg == "" {
			return nil, errors.New("empty directory name")
		}
		path, err := filepath.Abs(arg)
		if err != nil {
			return nil, err
		}
		if adding && !custom && path == home {
			continue
		}
		if os.Getenv("DRAGOON_RESOLVE_SYMLINKS") == "1" {
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil && adding {
				return nil, err
			}
			if err == nil {
				path = resolved
			}
		}
		if adding {
			for _, pattern := range patterns {
				match, err := filepath.Match(pattern, path)
				if err != nil {
					return nil, err
				}
				if match {
					continue outer
				}
			}
			info, err := os.Stat(path)
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				return nil, fmt.Errorf("%q is not a directory", path)
			}
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func query(db store.DB, args []string, out io.Writer) error {
	var q search.Query
	var list, interactive, scores bool
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	option := func(p *bool, short, long string) {
		fs.BoolVar(p, short, false, "")
		fs.BoolVar(p, long, false, "")
	}
	option(&list, "l", "list")
	option(&interactive, "i", "interactive")
	option(&q.All, "a", "all")
	option(&scores, "s", "score")
	fs.StringVar(&q.Base, "base-dir", "", "")
	fs.StringVar(&q.Exclude, "exclude", "", "")
	if err := fs.Parse(expandFlags(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(out, help)
			return nil
		}
		return err
	}
	if interactive && list {
		return errors.New("choose either --list or --interactive")
	}
	q.First = !list && !interactive
	q.Words = fs.Args()
	for _, dir := range []*string{&q.Base, &q.Exclude} {
		if *dir != "" {
			abs, err := filepath.Abs(*dir)
			if err == nil && os.Getenv("DRAGOON_RESOLVE_SYMLINKS") == "1" {
				if resolved, resolveErr := filepath.EvalSymlinks(abs); resolveErr == nil {
					abs = resolved
				}
			}
			if err != nil {
				return err
			}
			*dir = abs
		}
	}
	entries, err := db.Snapshot()
	if err != nil {
		return err
	}
	var rows []search.Result
	if interactive {
		ctx, cancel := context.WithCancel(context.Background())
		selected, err := picker.Pick(q.Stream(ctx, entries, time.Now()))
		cancel()
		if err != nil {
			return err
		}
		rows = []search.Result{selected}
	} else {
		rows = q.Run(entries, time.Now())
		if len(rows) == 0 && !list {
			return errors.New("no match found")
		}
	}
	for _, row := range rows {
		line := row.Path
		if scores {
			line = fmt.Sprintf("%6.1f %s", row.Score, row.Path)
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

// Accept combined short flags like -ls. Leave option values and words intact.
func expandFlags(args []string) []string {
	var expanded []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || !strings.HasPrefix(arg, "-") {
			return append(expanded, args[i:]...)
		}
		if len(arg) > 2 && arg[1] != '-' && strings.Trim(arg[1:], "ilsa") == "" {
			for _, r := range arg[1:] {
				expanded = append(expanded, "-"+string(r))
			}
		} else {
			expanded = append(expanded, arg)
			if (arg == "--base-dir" || arg == "--exclude") && i+1 < len(args) {
				i++
				expanded = append(expanded, args[i])
			}
		}
	}
	return expanded
}

func edit(db store.DB) error {
	reload := func(key tcell.Key, path string) ([]search.Result, error) {
		var err error
		switch key {
		case tcell.KeyCtrlW:
			err = db.Adjust(path, 1)
		case tcell.KeyCtrlS:
			err = db.Adjust(path, -1)
		case tcell.KeyCtrlD:
			err = db.Remove([]string{path})
		}
		if err != nil {
			return nil, err
		}
		all, err := db.Snapshot()
		if err != nil {
			return nil, err
		}
		return (search.Query{All: true}).Run(all, time.Now()), nil
	}
	rows, err := reload(tcell.KeyCtrlR, "")
	if err != nil {
		return err
	}
	return picker.RunEditor(rows, reload)
}
