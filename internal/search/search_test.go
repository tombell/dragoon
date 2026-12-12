package search

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tombell/dragoon/internal/store"
)

func TestScore(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		age  time.Duration
		want float64
	}{
		{-time.Hour, 8}, {time.Hour - time.Second, 8}, {time.Hour, 4}, {24 * time.Hour, 1}, {7 * 24 * time.Hour, 0.5},
	} {
		got := score(store.Entry{Rank: 2, Last: now.Add(-tc.age).Unix()}, now)
		if got != tc.want {
			t.Errorf("age %s: got %g, want %g", tc.age, got, tc.want)
		}
	}
}

func TestOrderedWords(t *testing.T) {
	for _, tc := range []struct {
		path, words string
		want        bool
	}{
		{"/Work/API", "work api", true}, {"/work/api/tests", "work api", false},
		{"/work/api", "work/", true}, {"/work/api/tests", "work/", false},
		{"/foo/bar", "foo o bar", false}, {"/foo/bar", "bar foo", false},
		{"/foo/bar", "oo/ba", true}, {"/foo/bar", "", true},
	} {
		if got := matches(tc.path, strings.Fields(tc.words)); got != tc.want {
			t.Errorf("match %q against %q: %v", tc.words, tc.path, got)
		}
	}
}

func TestQuery(t *testing.T) {
	now := time.Unix(1800000000, 0)
	existing := t.TempDir()
	rows := []store.Entry{
		{Path: "/workshop/a", Rank: 50}, {Path: "/work/b", Rank: 1, Last: 2},
		{Path: "/work/a", Rank: 1, Last: 2}, {Path: "/work/c", Rank: 1, Last: 3},
		{Path: "/work/d", Rank: 90}, {Path: existing, Rank: 1},
	}
	q := Query{Base: "/work", Exclude: "/work/d", All: true}
	want := []Result{{"/work/c", 0.25}, {"/work/a", 0.25}, {"/work/b", 0.25}}
	if got := q.Run(rows, now); !slices.Equal(got, want) {
		t.Errorf("order: %v", got)
	}
	q = Query{First: true}
	if got := q.Run([]store.Entry{{Path: existing + "/missing", Rank: 99}, {Path: existing, Rank: 1}}, now); len(got) != 1 || got[0].Path != existing {
		t.Errorf("first existing match: %v", got)
	}
}

func TestStreamMatchesQuery(t *testing.T) {
	now := time.Unix(1800000000, 0)
	dir := t.TempDir()
	file := dir + "/file"
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	entries := []store.Entry{
		{Path: dir, Rank: 1}, {Path: file, Rank: 3},
		{Path: dir + "/missing", Rank: 4}, {Path: t.TempDir(), Rank: 2},
	}
	for _, q := range []Query{{}, {First: true}, {All: true}, {Words: []string{"missing"}}} {
		var got []Result
		for row := range q.Stream(t.Context(), entries, now) {
			got = append(got, row)
		}
		if want := q.Run(entries, now); !slices.Equal(got, want) {
			t.Errorf("%+v: got %v, want %v", q, got, want)
		}
	}
}

func TestCancelScan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stalled := make(chan struct{})
		entries := []store.Entry{{Path: "/ready"}, {Path: "/slow"}, {Path: "/later"}}
		results := (Query{}).scan(ctx, entries, func(path string) bool {
			switch path {
			case "/ready":
				return true
			case "/slow":
				<-stalled
			default:
				t.Error("continued checking paths after cancellation")
			}
			return false
		})
		if first := <-results; first.Path != "/ready" {
			t.Errorf("first result: %v", first)
		}
		synctest.Wait()
		cancel()
		close(stalled)
		if _, ok := <-results; ok {
			t.Fatal("unexpected result after cancellation")
		}
	})
}

func TestCancelFullStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		out := (Query{All: true}).scan(ctx, make([]store.Entry, 1000), isDir)
		synctest.Wait()
		if len(out) != cap(out) {
			t.Fatal("expected the producer to be waiting on a full buffer")
		}
		cancel()
		synctest.Wait()
		for range cap(out) {
			<-out
		}
		if _, ok := <-out; ok {
			t.Fatal("producer did not exit after cancellation")
		}
	})
}
