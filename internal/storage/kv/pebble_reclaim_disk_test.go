//go:build osmiatest

package kv_test

import (
	"errors"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/testport"
	"github.com/osmiadb/osmia/internal/vfs"
)

// TestAFailedCompactionOfADeletedRangeTellsTheOwner writes one file of the
// tables, which Pebble does not compact on its own, and then makes the
// writes of the files of the tables fail. A delete of a range follows, with
// no other call. The compaction that the Store starts for the range meets
// the failure while no method of the Store runs, so the Store tells its
// owner, once, with the mark of a failed write. A broken Store leaves Pebble
// open with goroutines that wait for ever, so the test does not run in a
// bubble.
func TestAFailedCompactionOfADeletedRangeTellsTheOwner(t *testing.T) {
	var failing atomic.Bool
	fsys := vfs.NewFault(vfs.NewMem(), func(class vfs.Class, path string) error {
		if failing.Load() && class == vfs.ClassWrite && strings.HasSuffix(path, ".sst") {
			return errDisk
		}
		return nil
	})
	told := make(chan error, 8)
	s, err := kv.Open(fsys, "kv", kv.Options{OnBroken: func(err error) { told <- err }})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	writeFiles(t, s, 1, tableKey)
	failing.Store(true)
	var del kv.Batch
	del.DeleteRange(nil, nil)
	write(t, s, &del)
	if err := <-told; !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) {
		t.Errorf("the Store told its owner of %v, want %v with the mark of a failed write", err, errDisk)
	}
	if err := s.Close(); !errors.Is(err, errDisk) {
		t.Errorf("Close after the failed compaction returned %v, want %v", err, errDisk)
	}
	if n := len(told); n != 0 {
		t.Errorf("the Store told its owner %d more times, want once", n)
	}
}

// TestTheHoldComesAfterPebbleDeletedTheOldFiles turns on the hold of the
// goroutine that compacts the deleted ranges, and deletes every key of the
// tables. Pebble deletes the files that the compaction left in a goroutine
// of its own, after the compaction returned. The test holds the removal of
// each file that the tables had before the delete. While the removals wait,
// the goroutine does not reach the hold. When they end, it reaches the hold,
// and no file holds a value of a deleted key.
func TestTheHoldComesAfterPebbleDeletedTheOldFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		old := map[string]bool{}
		removals := make(chan struct{})
		mem := vfs.NewMem()
		// Pebble writes no file again after it made it, so a write to an
		// old file is its removal.
		fsys := vfs.NewFault(mem, func(class vfs.Class, name string) error {
			mu.Lock()
			hold := class == vfs.ClassWrite && old[path.Base(name)]
			mu.Unlock()
			if hold {
				<-removals
			}
			return nil
		})
		s := open(t, kv.Open, fsys)
		// The cleanups run in the reverse order of their registration, so
		// the hold ends before the Close of the Store, which waits for the
		// goroutine.
		testport.SetFault(testport.Disk, kv.FaultReclaimHold, true)
		t.Cleanup(func() { testport.SetFault(testport.Disk, kv.FaultReclaimHold, false) })
		var once sync.Once
		endRemovals := func() { once.Do(func() { close(removals) }) }
		defer endRemovals()

		fillTables(t, s, mem)
		names, err := mem.List("kv")
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		mu.Lock()
		for _, name := range names {
			if strings.HasSuffix(name, ".sst") || strings.HasSuffix(name, ".blob") {
				old[name] = true
			}
		}
		mu.Unlock()
		var del kv.Batch
		del.DeleteRange(nil, nil)
		write(t, s, &del)
		synctest.Wait()
		if n := testport.Stalled(testport.Disk, kv.FaultReclaimHold); n != 0 {
			t.Errorf("%d goroutines stall at the hold while the removals of the old files wait, want 0", n)
		}

		endRemovals()
		synctest.Wait()
		if n := testport.Stalled(testport.Disk, kv.FaultReclaimHold); n != 1 {
			t.Fatalf("%d goroutines stall at the hold after the removals of the old files, want 1", n)
		}
		var keys [][]byte
		for f := range tableFiles {
			for b := range tableBatches {
				for k := range tableKeys {
					keys = append(keys, tableKey(f, b, k))
				}
			}
		}
		if names := filesHolding(t, mem, keys); len(names) > 0 {
			t.Errorf("at the hold, the files %v hold values of the deleted keys", names)
		}
	})
}
