package kv_test

// The tests of the contract of the Store check the properties that the
// package documentation states, against Pebble. A new version of Pebble that
// changes one of them fails one of these tests.

import (
	"context"
	"errors"
	"fmt"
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

// TestContractTheSpaceOfARangeDeletionComesBackAfterAFlush fills several
// files of the tables, and deletes a range of the keys. The deletion stays
// in memory until a flush, so the space does not come back after the Write,
// also an hour later. After the Flush, the compactions of Pebble free the
// space with no other write and no other call. The test runs in a bubble, so
// that the hour is virtual time, and synctest.Wait waits until the
// compactions end.
func TestContractTheSpaceOfARangeDeletionComesBackAfterAFlush(t *testing.T) {
	const files, batches, keys = 4, 20, 50
	// key returns the key number k of the batch number b of the file
	// number f.
	key := func(f, b, k int) []byte { return fmt.Appendf(nil, "f%02d b%03d k%03d", f, b, k) }
	cases := []struct {
		name         string
		lower, upper []byte
		// kept is the part of the keys that the range does not delete.
		kept float64
	}{
		{"all the keys", nil, nil, 0},
		{"the keys of two files and of parts of the files around them", key(0, batches/2, 0), key(3, batches/2, 0), 0.25},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fsys := vfs.NewMem()
				s := open(t, fsys)
				// The values are random, so that the compression of the
				// tables keeps the size of the keys that remain.
				r := rand.New(rand.NewPCG(1, 2))
				for f := range files {
					for b := range batches {
						var batch kv.Batch
						for k := range keys {
							value := make([]byte, 100)
							for i := range value {
								value[i] = byte(r.Uint32())
							}
							batch.Set(key(f, b, k), value)
						}
						write(t, s, &batch)
					}
					flush(t, s)
				}
				synctest.Wait()
				full := used(t, fsys)

				var del kv.Batch
				del.DeleteRange(c.lower, c.upper)
				write(t, s, &del)
				sleep(t, time.Hour)
				synctest.Wait()
				if got := used(t, fsys); got < full {
					t.Errorf("an hour after the Write of the deletion, the files use %d bytes, less than the %d bytes before: Pebble flushed the deletion on its own", got, full)
				}

				flush(t, s)
				synctest.Wait()
				// The compactions free most of the space of the deleted
				// keys. The other space is the files of Pebble that
				// describe the tables.
				limit := uint64(float64(full)*c.kept) + full/10
				if got := used(t, fsys); got > limit {
					t.Errorf("after the Flush of the deletion, the files use %d bytes of %d, want at most %d", got, full, limit)
				}
			})
		})
	}
}
