//go:build osmiatest

package server

import (
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/jinford/osmiadb/internal/config"
	"github.com/jinford/osmiadb/internal/diskerr"
	"github.com/jinford/osmiadb/internal/halt"
	"github.com/jinford/osmiadb/internal/vfs"
)

// A checkpoint at the stop that cannot be made durable fails close with the
// mark of a failed write, so the server stops with write_failed. The WAL
// keeps the entries, and the next storage applies them again.
func TestStorageCloseFailsWhenTheCheckpointFails(t *testing.T) {
	const n = 5
	errDisk := errors.New("the disk failed")
	h, _, _ := testHalter()
	dir := filepath.Join(t.TempDir(), "data")
	checkpointFile := filepath.Join(dir, stateDir, "checkpoint.meta.tmp")
	var failing atomic.Bool
	fsys := vfs.NewFault(vfs.OS{}, func(class vfs.Class, path string) error {
		if failing.Load() && class == vfs.ClassSync && path == checkpointFile {
			return errDisk
		}
		return nil
	})
	s, err := openStorage(t.Context(), fsys, config.Config{DataDir: dir}, h)
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	appendCommitted(t, s, 0, n)
	failing.Store(true)
	err = s.close(true)
	if !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) {
		t.Fatalf("close = %v, want an error with %v and %v", err, errDisk, diskerr.ErrWriteFailed)
	}
	if got := halt.Record(err).Event(); got != "write_failed" {
		t.Errorf("the stop of the failed checkpoint writes the line of %s, want write_failed", got)
	}

	failing.Store(false)
	s, err = openStorage(t.Context(), fsys, config.Config{DataDir: dir}, h)
	if err != nil {
		t.Fatalf("open the storage again: %v", err)
	}
	if err := s.close(true); err != nil {
		t.Fatalf("close the storage again: %v", err)
	}
	s, err = openStorage(t.Context(), fsys, config.Config{DataDir: dir}, h)
	if err != nil {
		t.Fatalf("open the storage a third time: %v", err)
	}
	if s.start != n {
		t.Errorf("the storage starts at LSN %d, want the checkpoint at LSN %d", s.start, n)
	}
	if err := s.close(true); err != nil {
		t.Fatalf("close the storage a third time: %v", err)
	}
}
