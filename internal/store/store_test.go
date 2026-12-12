package store

import (
	"os"
	"strings"
	"testing"
	"time"
)

func snapshot(t *testing.T, db DB) []Entry {
	t.Helper()
	rows, err := db.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestVisits(t *testing.T) {
	db := DB{t.TempDir() + "/data/history.db"}
	if len(snapshot(t, db)) != 0 {
		t.Fatal("expected empty history")
	}
	if _, err := os.Stat(db.Path); !os.IsNotExist(err) {
		t.Fatal("read created a database")
	}
	when := time.Unix(1234, 0)
	if err := db.Visit([]string{"/a", "/a"}, when); err != nil {
		t.Fatal(err)
	}
	if err := db.Visit([]string{"/a", "/invalid\npath"}, when); err == nil {
		t.Fatal("accepted line break")
	}
	if got := snapshot(t, db); len(got) != 1 || got[0] != (Entry{"/a", 2, 1234}) {
		t.Fatalf("partial write: %v", got)
	}
	if err := db.Adjust("/a", 1); err != nil {
		t.Fatal(err)
	}
	if got := snapshot(t, db); got[0] != (Entry{"/a", 3, 1234}) {
		t.Fatalf("adjusted: %v", got)
	}
	if err := db.Remove([]string{"/a"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Adjust("/a", 1); err != nil {
		t.Fatal(err)
	}
	if len(snapshot(t, db)) != 0 {
		t.Error("edit recreated a removed path")
	}
}

func TestImportAndAge(t *testing.T) {
	db := DB{t.TempDir() + "/history.db"}
	fixture := "123\t0009999.00\t/a\tb\n124\t0000001.00\t/c\n"
	for _, bad := range []string{fixture + "broken", fixture + fixture, "0\tNaN\t/a", "0\t1\trelative"} {
		if db.ImportZoxide(strings.NewReader(bad)) == nil || len(snapshot(t, db)) != 0 {
			t.Fatal("accepted malformed import")
		}
	}
	if err := db.ImportZoxide(strings.NewReader(fixture)); err != nil {
		t.Fatal(err)
	}
	if db.ImportZoxide(strings.NewReader(fixture)) == nil {
		t.Fatal("overwrote history")
	}
	if got := snapshot(t, db); len(got) != 2 || got[0] != (Entry{"/a\tb", 9999, 123}) {
		t.Fatalf("import: %v", got)
	}
	if err := db.Visit([]string{"/a\tb"}, time.Unix(400, 0)); err != nil {
		t.Fatal(err)
	}
	if got := snapshot(t, db); len(got) != 1 || got[0].Rank < 8999 || got[0].Rank > 9000 {
		t.Fatalf("aging: %v", got)
	}
}

func TestConcurrentVisits(t *testing.T) {
	db := DB{t.TempDir() + "/history.db"}
	results := make(chan error, 6)
	for range cap(results) {
		go func() { results <- db.Visit([]string{"/work"}, time.Now()) }()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if got := snapshot(t, db); len(got) != 1 || got[0].Rank != 6 {
		t.Fatalf("lost updates: %v", got)
	}
}
