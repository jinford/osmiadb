//go:build osmiatest

package statemachine_test

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// errDisk is the error of the disk in the tests of failures.
var errDisk = errors.New("the disk failed on purpose")

// TestApplyStopsAfterAFailedWrite makes a write to one layer fail. The Apply
// fails, and the Machine refuses every later entry and the digest, because
// the layers can hold a part of the entry.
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
			failing.Store(true)
			if err := c.meet(l); err != nil && !errors.Is(err, errDisk) {
				t.Fatalf("the layer failed with %v, want %v", err, errDisk)
			}
			if err := m.Apply(2, mustEncode(t, statemachine.Entry{LeaderTime: history[1].at, Effects: history[1].effects})); !errors.Is(err, errDisk) {
				t.Fatalf("Apply returned %v, want %v", err, errDisk)
			}
			if m.AppliedLSN() != 1 {
				t.Errorf("AppliedLSN = %d after the failed Apply, want 1", m.AppliedLSN())
			}
			failing.Store(false)
			if err := m.Apply(2, mustEncode(t, statemachine.Entry{LeaderTime: history[1].at})); !errors.Is(err, errDisk) {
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
