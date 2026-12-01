package kv_test

// The tests of the store on Pebble that reach into Pebble, or into the names
// of the files that Pebble writes. They run only for the store on Pebble.

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/vfs"
)

// openAt opens a Store in the directory dir on fsys. It closes the Store at
// the end of the test, unless the test closed it.
func openAt(t *testing.T, fsys vfs.FS, dir string) kv.Store {
	t.Helper()
	s, err := kv.Open(fsys, dir, kv.Options{})
	if err != nil {
		t.Fatalf("Open %s: %v", dir, err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil && !errors.Is(err, kv.ErrClosed) {
			t.Errorf("Close %s: %v", dir, err)
		}
	})
	return s
}

// TestContractACheckpointHoldsOnlyTheFlushedBatches makes a checkpoint of
// Pebble before a Flush, and one after it. Pebble has no write-ahead log, so
// the checkpoint before the Flush does not hold the batch that is only in
// memory, and its applied record is older than the one of the Store.
func TestContractACheckpointHoldsOnlyTheFlushedBatches(t *testing.T) {
	fsys := vfs.NewMem()
	s := open(t, kv.Open, fsys)
	var first kv.Batch
	first.Set([]byte("a"), []byte("1"))
	first.SetApplied([]byte("first"))
	write(t, s, &first)
	flush(t, s)
	var second kv.Batch
	second.Set([]byte("b"), []byte("2"))
	second.SetApplied([]byte("second"))
	write(t, s, &second)
	if err := kv.Checkpoint(s, "before"); err != nil {
		t.Fatalf("checkpoint before the Flush: %v", err)
	}
	if got, err := s.Applied(); err != nil || string(got) != "second" {
		t.Fatalf("Applied of the Store = %q, %v, want \"second\", nil", got, err)
	}
	flush(t, s)
	if err := kv.Checkpoint(s, "after"); err != nil {
		t.Fatalf("checkpoint after the Flush: %v", err)
	}
	cases := []struct {
		dir     string
		want    []pair
		applied string
	}{
		{"before", []pair{{"a", "1"}}, "first"},
		{"after", []pair{{"a", "1"}, {"b", "2"}}, "second"},
	}
	for _, c := range cases {
		t.Run(c.dir, func(t *testing.T) {
			s := openAt(t, fsys, c.dir)
			if got := scan(t, s, nil, nil); !slices.Equal(got, c.want) {
				t.Errorf("the checkpoint holds %q, want %q", got, c.want)
			}
			if got, err := s.Applied(); err != nil || string(got) != c.applied {
				t.Errorf("Applied of the checkpoint = %q, %v, want %q, nil", got, err, c.applied)
			}
		})
	}
}

// otherKey returns the key number k of the batch number b of the file number
// f of keys after the tables.
func otherKey(f, b, k int) []byte { return fmt.Appendf(nil, "o%02d b%03d k%03d", f, b, k) }

// TestContractTheSpaceComesBackAfterTheDeletionReachedTheLastLevel deletes
// a range while a View from before it is open, and writes more files of
// other keys. The compactions that Pebble chooses move the deletion to the
// last level, next to the keys that it deletes, and keep both for the View.
// When the View closes, the compaction of the Store rewrites the files of the
// last level, and no file holds a value of a deleted key.
func TestContractTheSpaceComesBackAfterTheDeletionReachedTheLastLevel(t *testing.T) {
	for _, r := range deletedRanges[1:] {
		t.Run(r.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fsys := vfs.NewMem()
				s := open(t, kv.Open, fsys)
				full := fillTables(t, s, fsys)
				before := view(t, s)
				r.del(t, s)
				flush(t, s)
				writeFiles(t, s, 2*tableFiles, otherKey)
				synctest.Wait()
				if got := kv.LevelsOfRangeDeletions(s); !slices.Equal(got, []int{6}) {
					t.Fatalf("the files that hold a delete of a range are in the levels %v, want only in the last level 6", got)
				}
				others := used(t, fsys) - full
				if err := before.Close(); err != nil {
					t.Fatalf("Close of the View: %v", err)
				}
				synctest.Wait()
				r.checkReclaimed(t, fsys, full, others, "after the Close of the View")
			})
		})
	}
}

// TestAChangedByteIsCorruptedData changes a byte in the middle of the file
// of the tables after a Close. A checksum of the file does not match, so a
// Store that opens again on the file fails, or fails to read the keys, with
// the mark of corrupted data.
func TestAChangedByteIsCorruptedData(t *testing.T) {
	fsys := vfs.NewMem()
	s := open(t, kv.Open, fsys)
	var b kv.Batch
	for i := range 100 {
		b.Set(fmt.Appendf(nil, "key %03d", i), bytes.Repeat([]byte{byte(i)}, 100))
	}
	write(t, s, &b)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	names, err := fsys.List("kv")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(names, func(n string) bool { return strings.HasSuffix(n, ".sst") })
	if i < 0 {
		t.Fatalf("the store has the files %v, and none of tables", names)
	}
	path := filepath.Join("kv", names[i])
	data, err := vfs.ReadFile(fsys, path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := fsys.OpenReadWrite(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{data[len(data)/4] ^ 0xff}, int64(len(data)/4)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	corrupted := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, diskerr.ErrDataCorrupted) || errors.Is(err, diskerr.ErrWriteFailed) {
			t.Fatalf("%s returned %v, want an error with the mark of corrupted data", what, err)
		}
	}
	s, err = kv.Open(fsys, "kv", kv.Options{})
	if err != nil {
		corrupted("Open", err)
		return
	}
	corrupted("Scan", s.Scan(nil, nil, func([]byte, []byte) error { return nil }))
	if err := s.Close(); err != nil && !errors.Is(err, diskerr.ErrDataCorrupted) {
		t.Errorf("Close: %v", err)
	}
}
