//go:build osmiatest

package kv_test

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/jinford/osmiadb/internal/storage/kv"
	"github.com/jinford/osmiadb/internal/vfs"
)

// TestWriteIsDurableOnlyAfterFlush crashes the disk after a Write, and after
// a Flush. Pebble has no write-ahead log, so only the Flush keeps the batch.
func TestWriteIsDurableOnlyAfterFlush(t *testing.T) {
	rec := vfs.NewRecording(vfs.NewMem())
	s := open(t, rec)
	var b kv.Batch
	b.Set([]byte("a"), []byte("1"))
	b.SetApplied([]byte("record"))
	write(t, s, &b)

	afterCrash := func(t *testing.T) kv.Store {
		t.Helper()
		disk, err := rec.Crash(len(rec.Ops()), vfs.LoseUnsynced)
		if err != nil {
			t.Fatalf("Crash: %v", err)
		}
		return open(t, disk)
	}
	t.Run("after Write", func(t *testing.T) {
		s := afterCrash(t)
		checkGet(t, s, "a", nil)
		if got, err := s.Applied(); err != nil || got != nil {
			t.Errorf("Applied = %q, %v, want nil, nil", got, err)
		}
	})
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	t.Run("after Flush", func(t *testing.T) {
		s := afterCrash(t)
		checkGet(t, s, "a", ptr("1"))
		if got, err := s.Applied(); err != nil || string(got) != "record" {
			t.Errorf("Applied = %q, %v, want \"record\", nil", got, err)
		}
	})
}

// errDisk is the error of the disk in the tests of failures.
var errDisk = errors.New("the disk failed on purpose")

// TestAFailedFlushBreaksTheStore makes the writes or the syncs of the disk
// fail during a Flush. The Flush fails, and every later call returns the same
// error, because the Store no longer knows what the disk holds.
func TestAFailedFlushBreaksTheStore(t *testing.T) {
	for _, class := range []vfs.Class{vfs.ClassWrite, vfs.ClassSync} {
		t.Run(string(class), func(t *testing.T) {
			var failing atomic.Bool
			fsys := vfs.NewFault(vfs.NewMem(), func(c vfs.Class, _ string) error {
				if failing.Load() && c == class {
					return errDisk
				}
				return nil
			})
			s, err := kv.Open(fsys, "kv")
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			var b kv.Batch
			b.Set([]byte("a"), []byte("1"))
			write(t, s, &b)
			failing.Store(true)
			if err := s.Flush(); !errors.Is(err, errDisk) {
				t.Fatalf("Flush returned %v, want %v", err, errDisk)
			}
			calls := map[string]error{
				"Get":     func() error { _, _, err := s.Get([]byte("a")); return err }(),
				"Scan":    s.Scan(nil, nil, func([]byte, []byte) error { return nil }),
				"Write":   s.Write(&b),
				"Applied": func() error { _, err := s.Applied(); return err }(),
				"Flush":   s.Flush(),
				"Close":   s.Close(),
			}
			for name, err := range calls {
				if !errors.Is(err, errDisk) {
					t.Errorf("%s after the failed Flush returned %v, want %v", name, err, errDisk)
				}
			}
		})
	}
}
