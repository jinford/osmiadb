//go:build osmiatest

package kv_test

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/storage/kv"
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
