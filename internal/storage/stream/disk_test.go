//go:build osmiatest

package stream_test

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/jinford/osmiadb/internal/diskerr"
	"github.com/jinford/osmiadb/internal/storage/stream"
	"github.com/jinford/osmiadb/internal/vfs"
)

// TestSyncMakesTheWritesDurable crashes the disk before and after each Sync.
// A crash keeps only what a Sync made durable: the events, the new segments
// and streams, and the removed ones.
func TestSyncMakesTheWritesDurable(t *testing.T) {
	rec := vfs.NewRecording(vfs.NewMem())
	s := open(t, rec, small)
	afterCrash := func(t *testing.T) *stream.Store {
		t.Helper()
		disk, err := rec.Crash(len(rec.Ops()), vfs.LoseUnsynced)
		if err != nil {
			t.Fatalf("Crash: %v", err)
		}
		return open(t, disk, small)
	}
	sync := func(t *testing.T) {
		t.Helper()
		if err := s.Sync(); err != nil {
			t.Fatalf("Sync: %v", err)
		}
	}

	mustAppend(t, s, 1, 0, "e0", "e1", "e2")
	t.Run("after Append", func(t *testing.T) {
		checkStream(t, afterCrash(t), 1)
	})
	sync(t)
	t.Run("after Sync", func(t *testing.T) {
		checkStream(t, afterCrash(t), 1, "e0", "e1", "e2")
	})
	mustAppend(t, s, 1, 3, "e3", "e4")
	mustAppend(t, s, 2, 0, "f0")
	t.Run("after more appends", func(t *testing.T) {
		after := afterCrash(t)
		checkStream(t, after, 1, "e0", "e1", "e2")
		checkStream(t, after, 2)
	})
	sync(t)
	if err := s.Truncate(1, 1); err != nil {
		t.Fatalf("Truncate: %v", err)
	}
	if err := s.Truncate(2, 0); err != nil {
		t.Fatalf("Truncate: %v", err)
	}
	t.Run("after Truncate", func(t *testing.T) {
		after := afterCrash(t)
		checkStream(t, after, 1, "e0", "e1", "e2", "e3", "e4")
		checkStream(t, after, 2, "f0")
	})
	sync(t)
	t.Run("after Truncate and Sync", func(t *testing.T) {
		after := afterCrash(t)
		checkStream(t, after, 1, "e0")
		checkStream(t, after, 2)
	})
}

// errDisk is the error of the disk in the tests of failures.
var errDisk = errors.New("the disk failed on purpose")

// TestAFailedWriteBreaksTheStore makes a write or a sync of the disk fail.
// The call fails, and every later call returns the same error, because the
// files can hold a part of the write.
func TestAFailedWriteBreaksTheStore(t *testing.T) {
	cases := []struct {
		name  string
		class vfs.Class
		// do is the call that meets the failing disk.
		do func(s *stream.Store) error
	}{
		{"a new segment", vfs.ClassWrite, func(s *stream.Store) error { return s.Append(1, 2, events("e2", "e3")) }},
		{"a write to a segment", vfs.ClassWrite, func(s *stream.Store) error { return s.Append(1, 1, events("e1")) }},
		{"a new stream", vfs.ClassWrite, func(s *stream.Store) error { return s.Append(2, 0, events("f0")) }},
		{"a truncate", vfs.ClassWrite, func(s *stream.Store) error { return s.Truncate(1, 0) }},
		{"a sync", vfs.ClassSync, func(s *stream.Store) error { return s.Sync() }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var failing atomic.Bool
			fsys := vfs.NewFault(vfs.NewMem(), func(class vfs.Class, _ string) error {
				if failing.Load() && class == c.class {
					return errDisk
				}
				return nil
			})
			s, err := stream.Open(fsys, "streams", small)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			mustAppend(t, s, 1, 0, "e0")
			if c.name == "a new segment" {
				mustAppend(t, s, 1, 1, "e1")
			}
			failing.Store(true)
			if err := c.do(s); !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) || errors.Is(err, diskerr.ErrDataCorrupted) {
				t.Fatalf("the call returned %v, want %v with the mark of a failed write", err, errDisk)
			}
			calls := map[string]error{
				"Append":   s.Append(3, 0, events("g0")),
				"Scan":     s.Scan(1, func([]byte) error { return nil }),
				"Truncate": s.Truncate(1, 0),
				"Sync":     s.Sync(),
				"Close":    s.Close(),
			}
			for name, err := range calls {
				if !errors.Is(err, errDisk) {
					t.Errorf("%s after the failure returned %v, want %v", name, err, errDisk)
				}
			}
		})
	}
}

// TestAFailedReadIsCorruptedData makes the reads of the disk fail. Scan
// fails, and so does an Open that reads the segments, with the mark of
// corrupted data.
func TestAFailedReadIsCorruptedData(t *testing.T) {
	var failing atomic.Bool
	fsys := vfs.NewFault(vfs.NewMem(), func(class vfs.Class, _ string) error {
		if failing.Load() && class == vfs.ClassRead {
			return errDisk
		}
		return nil
	})
	s := open(t, fsys, small)
	mustAppend(t, s, 1, 0, "e0", "e1", "e2")
	failing.Store(true)
	corrupted := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrDataCorrupted) || errors.Is(err, diskerr.ErrWriteFailed) {
			t.Errorf("%s returned %v, want %v with the mark of corrupted data", what, err, errDisk)
		}
	}
	corrupted("Scan", s.Scan(1, func([]byte) error { return nil }))
	failing.Store(false)
	closeStore(t, s)
	failing.Store(true)
	reopened, err := stream.Open(fsys, "streams", small)
	if err == nil {
		closeStore(t, reopened)
	}
	corrupted("Open", err)
}
