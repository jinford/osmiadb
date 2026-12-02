//go:build osmiatest

package statemachine_test

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/vfs"
)

// errDisk is the error of the disk in the tests of failures.
var errDisk = errors.New("the disk failed on purpose")

// TestApplyStopsAfterAFailedWrite makes a write to one layer fail. The Apply
// fails with a failed write, which stops the process, and the Machine refuses
// every later entry, the digest, and a View, because the layers can hold a
// part of the entry. A channel of Wait for the entry closes.
func TestApplyStopsAfterAFailedWrite(t *testing.T) {
	cases := []struct {
		name string
		// dir is the directory of the layer whose writes fail.
		dir string
		// meet makes the layer meet the failing disk before the Apply.
		meet func(l layers) error
	}{
		{"the stream layer", "streams", func(layers) error { return nil }},
		{"the table / state layer", "kv", func(l layers) error { return l.tables.Flush() }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var failing atomic.Bool
			fsys := vfs.NewFault(vfs.NewMem(), func(class vfs.Class, path string) error {
				if failing.Load() && class == vfs.ClassWrite && strings.HasPrefix(path, c.dir) {
					return errDisk
				}
				return nil
			})
			l := openLayers(t, fsys, smallSegments)
			m, err := statemachine.New(l.tables, l.streams, statemachine.Start{})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			applyAll(t, m, history[0])
			waits := m.Views().Wait(2)
			failing.Store(true)
			if err := c.meet(l); err != nil && !errors.Is(err, errDisk) {
				t.Fatalf("the layer failed with %v, want %v", err, errDisk)
			}
			if err := m.Apply(2, mustEncode(t, logentry.Entry{LeaderTime: history[1].at, Mutations: history[1].mutations})); !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) {
				t.Fatalf("Apply returned %v, want an error with %v and %v", err, errDisk, diskerr.ErrWriteFailed)
			}
			if m.AppliedLSN() != 1 {
				t.Errorf("AppliedLSN = %d after the failed Apply, want 1", m.AppliedLSN())
			}
			if !isClosed(waits) {
				t.Error("the channel of Wait(2) is open after the failed Apply, want it closed")
			}
			if v, err := m.Views().View(); !errors.Is(err, errDisk) {
				if err == nil {
					closeView(t, v)
				}
				t.Errorf("View after the failed Apply returned %v, want %v", err, errDisk)
			}
			failing.Store(false)
			if err := m.Apply(2, mustEncode(t, logentry.Entry{LeaderTime: history[1].at})); !errors.Is(err, errDisk) {
				t.Errorf("Apply after the failed Apply returned %v, want %v", err, errDisk)
			}
			if _, err := m.Digest(); !errors.Is(err, errDisk) {
				t.Errorf("Digest after the failed Apply returned %v, want %v", err, errDisk)
			}
			if err := m.Close(); !errors.Is(err, errDisk) {
				t.Errorf("Close after the failed Apply returned %v, want %v", err, errDisk)
			}
		})
	}
}

// TestOpenStopsAfterAFailedWriteOfTheTables makes the first manifest of the
// Table / State layer fail to sync while Open makes the layers. Open fails
// with a failed write, which stops the process.
func TestOpenStopsAfterAFailedWriteOfTheTables(t *testing.T) {
	fsys := vfs.NewFault(vfs.NewMem(), func(class vfs.Class, path string) error {
		if class == vfs.ClassSync && strings.HasPrefix(path, "state/kv/") && strings.Contains(path, ".manifest") {
			return errDisk
		}
		return nil
	})
	m, err := statemachine.Open(fsys, "state", statemachine.Options{Clock: clock.Real{}})
	if !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) {
		t.Errorf("Open returned %v, want an error with %v and %v", err, errDisk, diskerr.ErrWriteFailed)
	}
	if err == nil {
		if err := m.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}
}

// TestCheckpointStopsAfterAFailedWrite makes one write or sync of a
// checkpoint fail. The Checkpoint fails with a failed write, which stops the
// process, and the Machine refuses every later
// entry, checkpoint, and snapshot, because a failed sync cannot be tried
// again. Open on the disk then starts at the checkpoint before, and the
// entries after it build the state.
func TestCheckpointStopsAfterAFailedWrite(t *testing.T) {
	cases := []struct {
		name  string
		class vfs.Class
		path  string
	}{
		{"a sync of the stream layer", vfs.ClassSync, "state/streams/"},
		{"a write of the table / state layer", vfs.ClassWrite, "state/kv/"},
		{"a write of the checkpoint file", vfs.ClassWrite, "state/checkpoint.meta.tmp"},
		{"a sync of the checkpoint file", vfs.ClassSync, "state/checkpoint.meta.tmp"},
		{"a sync of the directory", vfs.ClassSync, "state"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			disk := vfs.NewMem()
			var failing atomic.Bool
			fsys := vfs.NewFault(disk, func(class vfs.Class, path string) error {
				// A path that ends in a slash names the files under it.
				under := strings.HasSuffix(c.path, "/") && strings.HasPrefix(path, c.path)
				if failing.Load() && class == c.class && (path == c.path || under) {
					return errDisk
				}
				return nil
			})
			m, err := statemachine.Open(fsys, "state", statemachine.Options{Clock: clock.Real{}})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			applyAll(t, m, history[:2]...)
			if err := m.Checkpoint(); err != nil {
				t.Fatalf("Checkpoint: %v", err)
			}
			applyAll(t, m, history[2:4]...)
			failing.Store(true)
			if err := m.Checkpoint(); !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) {
				t.Fatalf("Checkpoint returned %v, want an error with %v and %v", err, errDisk, diskerr.ErrWriteFailed)
			}
			failing.Store(false)
			if err := m.Apply(5, mustEncode(t, logentry.Entry{LeaderTime: history[4].at, Mutations: history[4].mutations})); !errors.Is(err, errDisk) {
				t.Errorf("Apply after the failed Checkpoint returned %v, want %v", err, errDisk)
			}
			if err := m.Checkpoint(); !errors.Is(err, errDisk) {
				t.Errorf("Checkpoint after the failed Checkpoint returned %v, want %v", err, errDisk)
			}
			if _, err := m.Snapshot(); !errors.Is(err, errDisk) {
				t.Errorf("Snapshot after the failed Checkpoint returned %v, want %v", err, errDisk)
			}
			if err := m.Close(); !errors.Is(err, errDisk) {
				t.Errorf("Close after the failed Checkpoint returned %v, want %v", err, errDisk)
			}
			again, err := statemachine.Open(disk, "state", statemachine.Options{Clock: clock.Real{}})
			if err != nil {
				t.Fatalf("Open after the failed Checkpoint: %v", err)
			}
			defer func() {
				if err := again.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			}()
			if again.AppliedLSN() != 2 && again.AppliedLSN() != 4 {
				t.Fatalf("Open after the failed Checkpoint started at LSN %d, want LSN 2 or LSN 4", again.AppliedLSN())
			}
			applyAll(t, again, history[again.AppliedLSN():]...)
			if got, want := digest(t, again), digest(t, build(t, history...)); got != want {
				t.Errorf("after the entries after the checkpoint, the state digest is %s, want %s", got, want)
			}
		})
	}
}

// TestRestoreStopsAfterAFailedWrite makes a write of a Restore fail. The
// Restore fails, and the Machine refuses every later entry. Open on the disk
// then starts at the empty state, so the Log Layer passes the snapshot again.
func TestRestoreStopsAfterAFailedWrite(t *testing.T) {
	s := snapshot(t, build(t, history...))
	for _, dir := range []string{"state/streams/", "state/kv/"} {
		t.Run(dir, func(t *testing.T) {
			disk := vfs.NewMem()
			var failing atomic.Bool
			fsys := vfs.NewFault(disk, func(class vfs.Class, path string) error {
				if failing.Load() && (class == vfs.ClassWrite || class == vfs.ClassSync) && strings.HasPrefix(path, dir) {
					return errDisk
				}
				return nil
			})
			m, err := statemachine.Open(fsys, "state", statemachine.Options{Clock: clock.Real{}})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			applyAll(t, m, history[:2]...)
			failing.Store(true)
			if err := m.Restore(s); !errors.Is(err, errDisk) {
				t.Fatalf("Restore returned %v, want %v", err, errDisk)
			}
			failing.Store(false)
			if err := m.Apply(3, mustEncode(t, logentry.Entry{LeaderTime: history[2].at, Mutations: history[2].mutations})); !errors.Is(err, errDisk) {
				t.Errorf("Apply after the failed Restore returned %v, want %v", err, errDisk)
			}
			if err := m.Restore(s); !errors.Is(err, errDisk) {
				t.Errorf("Restore after the failed Restore returned %v, want %v", err, errDisk)
			}
			if err := m.Close(); !errors.Is(err, errDisk) {
				t.Errorf("Close after the failed Restore returned %v, want %v", err, errDisk)
			}
			again, err := statemachine.Open(disk, "state", statemachine.Options{Clock: clock.Real{}})
			if err != nil {
				t.Fatalf("Open after the failed Restore: %v", err)
			}
			defer func() {
				if err := again.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			}()
			if again.AppliedLSN() != 0 {
				t.Fatalf("Open after the failed Restore started at LSN %d, want LSN 0", again.AppliedLSN())
			}
			restore(t, again, s)
			if got, want := digest(t, again), digest(t, build(t, history...)); got != want {
				t.Errorf("after the second Restore, the state digest is %s, want %s", got, want)
			}
		})
	}
}
