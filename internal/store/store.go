// Package store keeps directory history in short-lived bbolt transactions.
package store

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
)

type Entry struct {
	Path string
	Rank float64
	Last int64
}

type DB struct{ Path string }

func Default() (DB, error) {
	dir := os.Getenv("DRAGOON_DATA_DIR")
	if dir == "" {
		root := os.Getenv("XDG_DATA_HOME")
		if !filepath.IsAbs(root) {
			home, err := os.UserHomeDir()
			if err != nil {
				return DB{}, err
			}
			root = filepath.Join(home, ".local", "share")
		}
		dir = filepath.Join(root, "dragoon")
	}
	if !filepath.IsAbs(dir) {
		return DB{}, errors.New("DRAGOON_DATA_DIR must be absolute")
	}
	return DB{filepath.Join(dir, "history.db")}, nil
}

// A separate bucket name allows future schema migrations. Keys are absolute
// paths. Each value is a float64 rank followed by a Unix timestamp, big endian.
var bucket = []byte("visits-v1")
var totalKey = []byte("total") // Cannot be an absolute path.

func (db DB) with(write bool, f func(*bolt.Bucket) error) (err error) {
	if write {
		if err = os.MkdirAll(filepath.Dir(db.Path), 0700); err != nil {
			return err
		}
	}
	file, err := bolt.Open(db.Path, 0600, &bolt.Options{ReadOnly: !write, Timeout: time.Second})
	if !write && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if write {
		return file.Update(func(tx *bolt.Tx) error {
			b, err := tx.CreateBucketIfNotExists(bucket)
			if err != nil {
				return err
			}
			return f(b)
		})
	}
	return file.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		if b == nil {
			return nil
		}
		return f(b)
	})
}

func valid(e Entry) bool {
	return filepath.IsAbs(e.Path) && utf8.ValidString(e.Path) && !strings.ContainsAny(e.Path, "\x00\r\n") && e.Rank > 0 && !math.IsInf(e.Rank, 0) && e.Last >= 0
}

func decode(path string, v []byte) (Entry, error) {
	if len(v) == 16 {
		e := Entry{path, math.Float64frombits(binary.BigEndian.Uint64(v)), int64(binary.BigEndian.Uint64(v[8:]))}
		if valid(e) {
			return e, nil
		}
	}
	return Entry{}, fmt.Errorf("invalid history entry %q", path)
}

func entries(b *bolt.Bucket) ([]Entry, error) {
	var all []Entry
	err := b.ForEach(func(k, v []byte) error {
		if string(k) == string(totalKey) {
			return nil
		}
		e, err := decode(string(k), v)
		if err != nil {
			return err
		}
		all = append(all, e)
		return nil
	})
	return all, err
}

func (db DB) Snapshot() (all []Entry, err error) {
	err = db.with(false, func(b *bolt.Bucket) error {
		var readErr error
		all, readErr = entries(b)
		return readErr
	})
	return
}

func put(b *bolt.Bucket, e Entry) error {
	if e.Rank <= 0 {
		return b.Delete([]byte(e.Path))
	}
	if !valid(e) {
		return fmt.Errorf("invalid history entry %q", e.Path)
	}
	buf := binary.BigEndian.AppendUint64(nil, math.Float64bits(e.Rank))
	return b.Put([]byte(e.Path), binary.BigEndian.AppendUint64(buf, uint64(e.Last)))
}

const maxRank = 10000

func saveTotal(b *bolt.Bucket, total float64) error {
	if total > maxRank {
		all, err := entries(b)
		if err != nil {
			return err
		}
		factor := 0.9 * maxRank / total
		total = 0
		for _, e := range all {
			e.Rank *= factor
			if e.Rank < 1 {
				e.Rank = 0
			}
			if err := put(b, e); err != nil {
				return err
			}
			total += e.Rank
		}
	}
	return writeTotal(b, total)
}

func writeTotal(b *bolt.Bucket, total float64) error {
	return b.Put(totalKey, binary.BigEndian.AppendUint64(nil, math.Float64bits(total)))
}

func (db DB) change(paths []string, update func(*Entry)) error {
	return db.with(true, func(b *bolt.Bucket) error {
		var total float64
		if v := b.Get(totalKey); v != nil {
			if len(v) != 8 {
				return errors.New("invalid total rank")
			}
			total = math.Float64frombits(binary.BigEndian.Uint64(v))
		}
		for _, path := range paths {
			e := Entry{Path: path}
			if v := b.Get([]byte(path)); v != nil {
				var err error
				e, err = decode(path, v)
				if err != nil {
					return err
				}
			}
			before := e.Rank
			update(&e)
			if err := put(b, e); err != nil {
				return err
			}
			total += max(0, e.Rank) - before
		}
		return saveTotal(b, total)
	})
}

func (db DB) Visit(paths []string, now time.Time) error {
	return db.change(paths, func(e *Entry) { e.Rank++; e.Last = now.Unix() })
}

func (db DB) Remove(paths []string) error {
	return db.change(paths, func(e *Entry) { e.Rank = 0 })
}

// Adjust uses the latest rank and never resurrects a removed directory.
func (db DB) Adjust(path string, delta int) error {
	return db.change([]string{path}, func(e *Entry) {
		if e.Rank > 0 {
			e.Rank += float64(delta)
		}
	})
}
