// Package search matches ordered path fragments and ranks directory visits.
package search

import (
	"cmp"
	"context"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tombell/dragoon/internal/store"
)

type Result struct {
	Path  string
	Score float64
}

type Query struct {
	Words         []string
	Base, Exclude string
	All, First    bool
}

func score(e store.Entry, now time.Time) float64 {
	age := now.Sub(time.Unix(e.Last, 0))
	switch {
	case age < time.Hour:
		return e.Rank * 4
	case age < 24*time.Hour:
		return e.Rank * 2
	case age < 7*24*time.Hour:
		return e.Rank / 2
	default:
		return e.Rank / 4
	}
}

func matches(path string, terms []string) bool {
	if len(terms) == 0 {
		return true
	}
	rest := strings.ToLower(path)
	// Search from the right so the last term can reach the final component.
	for i := len(terms) - 1; i >= 0; i-- {
		pos := strings.LastIndex(rest, terms[i])
		if pos < 0 || (i == len(terms)-1 && strings.Contains(rest[pos+len(terms[i]):], "/")) {
			return false
		}
		rest = rest[:pos]
	}
	return true
}

func (q Query) ranked(entries []store.Entry, now time.Time) []store.Entry {
	terms := make([]string, len(q.Words))
	for i, word := range q.Words {
		terms[i] = strings.ToLower(word)
	}
	var candidates []store.Entry
	prefix := strings.TrimSuffix(q.Base, "/") + "/"
	for _, e := range entries {
		if e.Path == q.Exclude || (q.Base != "" && e.Path != q.Base && !strings.HasPrefix(e.Path, prefix)) {
			continue
		}
		if matches(e.Path, terms) {
			e.Rank = score(e, now)
			candidates = append(candidates, e)
		}
	}
	slices.SortFunc(candidates, func(a, b store.Entry) int {
		return cmp.Or(cmp.Compare(b.Rank, a.Rank), cmp.Compare(b.Last, a.Last), cmp.Compare(a.Path, b.Path))
	})
	return candidates
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (q Query) Run(entries []store.Entry, now time.Time) []Result {
	var out []Result
	q.walk(context.Background(), q.ranked(entries, now), isDir, func(r Result) {
		out = append(out, r)
	})
	return out
}

// Stream checks directories in rank order. The caller must cancel ctx when
// the picker exits, including when it selects a result before the scan ends.
func (q Query) Stream(ctx context.Context, entries []store.Entry, now time.Time) <-chan Result {
	return q.scan(ctx, q.ranked(entries, now), isDir)
}

func (q Query) scan(ctx context.Context, candidates []store.Entry, exists func(string) bool) <-chan Result {
	out := make(chan Result, 256)
	go func() {
		defer close(out)
		q.walk(ctx, candidates, exists, func(row Result) {
			select {
			case out <- row:
			case <-ctx.Done():
			}
		})
	}()
	return out
}

func (q Query) walk(ctx context.Context, candidates []store.Entry, exists func(string) bool, yield func(Result)) {
	for _, e := range candidates {
		if ctx.Err() != nil {
			return
		}
		if !q.All && !exists(e.Path) {
			continue
		}
		yield(Result{e.Path, e.Rank})
		if q.First {
			return
		}
	}
}
