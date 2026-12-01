package kv_test

// The tests of the contract of the Store check the properties that the
// package documentation states, against Pebble. A new version of Pebble that
// changes one of them fails one of these tests.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"testing"
	"testing/synctest"
	"time"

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

// flush flushes s, and fails the test on an error.
func flush(t *testing.T, s kv.Store) {
	t.Helper()
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
}

// used returns the space that the files on fsys use.
func used(t *testing.T, fsys *vfs.Mem) uint64 {
	t.Helper()
	space, err := fsys.Statfs("kv")
	if err != nil {
		t.Fatalf("Statfs: %v", err)
	}
	return space.Used
}

// sleep waits for d of the virtual time of the bubble of t.
func sleep(t *testing.T, d time.Duration) {
	//testcheck:allow only tests in a bubble of testing/synctest call sleep, so the limit is virtual time
	ctx, cancel := context.WithTimeout(t.Context(), d)
	defer cancel()
	<-ctx.Done()
}

// TestContractACheckpointHoldsOnlyTheFlushedBatches makes a checkpoint of
// Pebble before a Flush, and one after it. Pebble has no write-ahead log, so
// the checkpoint before the Flush does not hold the batch that is only in
// memory, and its applied record is older than the one of the Store.
func TestContractACheckpointHoldsOnlyTheFlushedBatches(t *testing.T) {
	fsys := vfs.NewMem()
	s := open(t, fsys)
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

// The tables of the tests of the space of a delete of a range: files of the
// tables, each of batches of keys. tableKey returns the key number k of the
// batch number b of the file number f.
const tableFiles, tableBatches, tableKeys = 4, 20, 50

func tableKey(f, b, k int) []byte { return fmt.Appendf(nil, "f%02d b%03d k%03d", f, b, k) }

// fillTables writes the keys of the tables to s, and flushes after each file.
// It waits until the compactions of Pebble ended, and returns the space that
// the files use then.
func fillTables(t *testing.T, s kv.Store, fsys *vfs.Mem) uint64 {
	t.Helper()
	writeFiles(t, s, tableFiles, tableKey)
	synctest.Wait()
	return used(t, fsys)
}

// writeFiles writes the keys of files files to s, each with a random value,
// and flushes after each file. key gives the key number k of the batch number
// b of the file number f. The values are random, so that the compression of
// the tables keeps their size, and a file holds the bytes of each value as
// they are. tableValue gives the value of each key of the tables.
func writeFiles(t *testing.T, s kv.Store, files int, key func(f, b, k int) []byte) {
	t.Helper()
	for f := range files {
		for b := range tableBatches {
			var batch kv.Batch
			for k := range tableKeys {
				batch.Set(key(f, b, k), tableValue(key(f, b, k)))
			}
			write(t, s, &batch)
		}
		flush(t, s)
	}
}

// tableValue returns the random value of the key k.
func tableValue(k []byte) []byte {
	seed := uint64(0)
	for _, c := range k {
		seed = seed*131 + uint64(c)
	}
	r := rand.New(rand.NewPCG(seed, 2))
	value := make([]byte, 100)
	for i := range value {
		value[i] = byte(r.Uint32())
	}
	return value
}

// filesHolding returns the names of the files of the Store in the directory
// "kv" of fsys that hold the bytes of a value of one of the keys.
func filesHolding(t *testing.T, fsys vfs.FS, keys [][]byte) []string {
	t.Helper()
	names, err := fsys.List("kv")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var out []string
	for _, name := range names {
		f, err := fsys.Open("kv/" + name)
		if err != nil {
			t.Fatalf("Open %s: %v", name, err)
		}
		data, err := io.ReadAll(f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for _, k := range keys {
			if bytes.Contains(data, tableValue(k)) {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

// deletedRange is a delete of a range of the keys of the tables.
type deletedRange struct {
	name         string
	lower, upper []byte
	// kept is the part of the keys that the range does not delete.
	kept float64
}

// deletedRanges are the deletes of the tests: one of all the keys, one that
// covers two files only in part, and one of a small part of one file. Only a
// compaction frees the space of the parts of the files. Pebble does not
// choose a compaction of the last level on its own for a delete of a small
// part of a file.
var deletedRanges = []deletedRange{
	{"all the keys", nil, nil, 0},
	{"the keys of two files and of parts of the files around them", tableKey(0, tableBatches/2, 0), tableKey(3, tableBatches/2, 0), 0.25},
	{"a small part of one file", tableKey(1, 8, 0), tableKey(1, 13, 0), 0.9375},
}

// keys returns the keys of the tables that r deletes.
func (r deletedRange) keys() [][]byte {
	var out [][]byte
	for f := range tableFiles {
		for b := range tableBatches {
			for k := range tableKeys {
				key := tableKey(f, b, k)
				if bytes.Compare(key, r.lower) >= 0 && (r.upper == nil || bytes.Compare(key, r.upper) < 0) {
					out = append(out, key)
				}
			}
		}
	}
	return out
}

// checkReclaimed checks that no file of the Store holds a value of a key
// that r deleted, and that the files use at most the space that remains
// after r, when the tables used full before it, and other keys use others.
func (r deletedRange) checkReclaimed(t *testing.T, fsys *vfs.Mem, full, others uint64, when string) {
	t.Helper()
	if names := filesHolding(t, fsys, r.keys()); len(names) > 0 {
		t.Errorf("%s, the files %v hold values of the deleted keys", when, names)
	}
	if got, limit := used(t, fsys), r.spaceAfter(full)+others; got > limit {
		t.Errorf("%s, the files use %d bytes, want at most %d: the tables used %d bytes before the deletion, and the other keys use %d", when, got, limit, full, others)
	}
}

// spaceAfter returns the most space that the files may use after the
// compactions of the delete r ended, when they used full before it. The
// compactions free most of the space of the deleted keys. The other space is
// the files of Pebble that describe the tables: a tenth of the deleted part,
// and at least 4 KiB.
func (r deletedRange) spaceAfter(full uint64) uint64 {
	deleted := float64(full) * (1 - r.kept)
	return uint64(float64(full)*r.kept + max(deleted/10, 4096))
}

// del writes the delete of r to s.
func (r deletedRange) del(t *testing.T, s kv.Store) {
	t.Helper()
	var b kv.Batch
	b.DeleteRange(r.lower, r.upper)
	write(t, s, &b)
}

// count returns the number of the keys that reader reads.
func count(t *testing.T, reader kv.Reader) int {
	t.Helper()
	n := 0
	if err := reader.Scan(nil, nil, func(_, _ []byte) error {
		n++
		return nil
	}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	return n
}

// TestContractTheSpaceOfARangeDeletionComesBackWithNoOtherCall fills several
// files of the tables, and deletes a range of the keys. The deletion stays
// in memory, and Pebble does not flush it on its own. The Store flushes it,
// and compacts the range, with no other write and no other call. The test
// runs in a bubble, so that synctest.Wait waits until the compactions end.
func TestContractTheSpaceOfARangeDeletionComesBackWithNoOtherCall(t *testing.T) {
	for _, r := range deletedRanges {
		t.Run(r.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fsys := vfs.NewMem()
				s := open(t, fsys)
				full := fillTables(t, s, fsys)
				r.del(t, s)
				synctest.Wait()
				r.checkReclaimed(t, fsys, full, 0, "after the Write of the deletion")
			})
		})
	}
}

// TestContractAViewDelaysTheSpaceOfARangeDeletion takes a View before a
// delete of a range, and one after it. The View before reads the keys of the
// range, so the files keep them while it is open, also an hour later. The
// View after reads no key of the range, and does not delay the space. When
// the View before closes, the space comes back with no other call. The hour
// is virtual time.
func TestContractAViewDelaysTheSpaceOfARangeDeletion(t *testing.T) {
	r := deletedRanges[0]
	synctest.Test(t, func(t *testing.T) {
		fsys := vfs.NewMem()
		s := open(t, fsys)
		full := fillTables(t, s, fsys)
		before := view(t, s)
		r.del(t, s)
		after := view(t, s)
		sleep(t, time.Hour)
		synctest.Wait()
		if got := used(t, fsys); got < full {
			t.Errorf("an hour after the Write of the deletion, with a View from before it, the files use %d bytes, less than the %d bytes before", got, full)
		}
		if got, want := count(t, before), tableFiles*tableBatches*tableKeys; got != want {
			t.Errorf("the View from before the deletion reads %d keys, want %d", got, want)
		}
		if got := count(t, after); got != 0 {
			t.Errorf("the View from after the deletion reads %d keys, want 0", got)
		}

		if err := after.Close(); err != nil {
			t.Fatalf("Close of the View from after the deletion: %v", err)
		}
		synctest.Wait()
		if got := used(t, fsys); got < full {
			t.Errorf("after the Close of the View from after the deletion, the files use %d bytes, less than the %d bytes before: the compaction did not wait for the View from before", got, full)
		}
		if err := before.Close(); err != nil {
			t.Fatalf("Close of the View from before the deletion: %v", err)
		}
		synctest.Wait()
		r.checkReclaimed(t, fsys, full, 0, "after the Close of the View from before the deletion")
	})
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
				s := open(t, fsys)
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

// TestContractOpenCompactsTheRangeDeletionsThatTheFilesHold makes a delete
// of a range durable while a View from before it is open, and closes the
// Store, which closes the View. The compaction of the range did not run, so
// the files hold the deletion and the keys. The Store that opens again on
// the files compacts the range with no other call.
func TestContractOpenCompactsTheRangeDeletionsThatTheFilesHold(t *testing.T) {
	for _, r := range deletedRanges {
		t.Run(r.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fsys := vfs.NewMem()
				s := open(t, fsys)
				full := fillTables(t, s, fsys)
				view(t, s)
				r.del(t, s)
				flush(t, s)
				if err := s.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
				open(t, fsys)
				synctest.Wait()
				r.checkReclaimed(t, fsys, full, 0, "after the open")
			})
		})
	}
}
