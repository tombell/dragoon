package store

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	bolt "go.etcd.io/bbolt"
)

// ImportZoxide reads zoxide 0.11's tab-separated database. Parse and validate
// everything before taking the write lock, including paths containing tabs.
func (db DB) ImportZoxide(r io.Reader) error {
	scanner := bufio.NewScanner(r)
	var rows []Entry
	seen := make(map[string]bool)
	var total float64
	for scanner.Scan() {
		line := scanner.Text()
		if len(rows) == 0 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		stamp, rest, _ := strings.Cut(line, "\t")
		weight, path, _ := strings.Cut(rest, "\t")
		last, tErr := strconv.ParseInt(stamp, 10, 64)
		rank, rErr := strconv.ParseFloat(weight, 64)
		row := Entry{Path: path, Rank: rank, Last: last}
		total += rank
		if tErr != nil || rErr != nil || !valid(row) || seen[path] || math.IsInf(total, 0) {
			return fmt.Errorf("invalid or duplicate zoxide record on line %d", len(rows)+1)
		}
		seen[path] = true
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return db.with(true, func(b *bolt.Bucket) error {
		k, _ := b.Cursor().Seek([]byte("/"))
		if k != nil && k[0] == '/' {
			return errors.New("import requires empty history")
		}
		for _, e := range rows {
			if err := put(b, e); err != nil {
				return err
			}
		}
		return writeTotal(b, total)
	})
}

// ExportZoxide writes history in the format ImportZoxide reads. Ranks keep full
// precision so another build can import them unchanged.
func (db DB) ExportZoxide(w io.Writer) error {
	all, err := db.Snapshot()
	if err != nil {
		return err
	}
	for _, e := range all {
		if _, err := fmt.Fprintf(w, "%d\t%s\t%s\n", e.Last, strconv.FormatFloat(e.Rank, 'f', -1, 64), e.Path); err != nil {
			return err
		}
	}
	return nil
}
