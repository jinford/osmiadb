//go:build osmiatest

package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/config"
	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/gen/defs/storagefixed"
	"github.com/osmiadb/osmia/internal/halt"
	"github.com/osmiadb/osmia/internal/logging"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/vfs"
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
	s, err := openStorage(t.Context(), fsys, config.Config{DataDir: dir}, clock.Real{}, h)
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
	s, err = openStorage(t.Context(), fsys, config.Config{DataDir: dir}, clock.Real{}, h)
	if err != nil {
		t.Fatalf("open the storage again: %v", err)
	}
	if err := s.close(true); err != nil {
		t.Fatalf("close the storage again: %v", err)
	}
	s, err = openStorage(t.Context(), fsys, config.Config{DataDir: dir}, clock.Real{}, h)
	if err != nil {
		t.Fatalf("open the storage a third time: %v", err)
	}
	if s.saved != n {
		t.Errorf("the storage starts at LSN %d, want the checkpoint at LSN %d", s.saved, n)
	}
	if err := s.close(true); err != nil {
		t.Fatalf("close the storage a third time: %v", err)
	}
}

// The Table / State layer writes its data to the disk in its own goroutine.
// When such a write fails while the Log Layer passes no entry to the State
// Machine, no call returns the error. The goroutine that meets the failure
// stops the process through the Halter, with write_failed, and the layer does
// not try the write again.
func TestStorageStopsWhenTheTablesFailWhileNoEntryIsApplied(t *testing.T) {
	errDisk := errors.New("the disk failed")
	// The first write of a new data file or value file of the tables, which
	// the first flush makes, waits in the disk until release closes, and
	// then fails. The tables write each such file under a temporary name,
	// and the manifest under a name with .manifest.
	started, release := make(chan struct{}), make(chan struct{})
	var failed atomic.Int64
	tables := filepath.Join(stateDir, "kv")
	fsys := vfs.NewFault(vfs.OS{}, func(class vfs.Class, path string) error {
		newFile := strings.HasSuffix(filepath.Dir(path), tables) && strings.HasSuffix(path, ".tmp") && !strings.Contains(filepath.Base(path), ".manifest")
		if class == vfs.ClassWrite && newFile {
			if failed.Add(1) == 1 {
				close(started)
			}
			<-release
			return errDisk
		}
		return nil
	})
	var buf bytes.Buffer
	stopped := make(chan int, 8)
	h := halt.New(logging.New(&buf, slog.LevelInfo), func(code int) { stopped <- code })
	s, err := openStorage(t.Context(), fsys, config.Config{DataDir: filepath.Join(t.TempDir(), "data")}, clock.Real{}, h)
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	// The Log Layer stops passing entries, so that only the test calls the
	// State Machine, and no call runs when the write fails.
	s.stop()
	if err := <-s.ran; !errors.Is(err, context.Canceled) {
		t.Fatalf("the Log Layer stopped passing entries with %v, want %v", err, context.Canceled)
	}
	// Each entry has one put of 1 MiB. The Table / State layer freezes its
	// memtable at the first write after the memtable is full, and its
	// goroutine flushes it. It makes a write wait only when the next
	// memtable is full too, so each Apply returns.
	value := make([]byte, 1<<20)
	for i := range storagefixed.MemtableSize/int64(len(value)) + 1 {
		data, err := statemachine.EncodeEntry(statemachine.Entry{
			LeaderTime: time.Unix(int64(i), 0),
			Effects:    []statemachine.Effect{statemachine.TablePut{Key: fmt.Appendf(nil, "k%d", i), Value: value}},
		})
		if err != nil {
			t.Fatalf("encode entry %d: %v", i, err)
		}
		if err := s.machine.Apply(statemachine.LSN(i+1), data); err != nil {
			t.Fatalf("apply entry %d: %v", i, err)
		}
	}
	<-started
	select {
	case code := <-stopped:
		t.Fatalf("the process stopped with the exit code %d before the disk failed", code)
	default:
	}
	close(release)
	if code := <-stopped; code != 1 {
		t.Errorf("the stop has the exit code %d, want 1", code)
	}
	if got := buf.String(); !strings.Contains(got, `"event":"write_failed"`) || !strings.Contains(got, tables) {
		t.Errorf("the stop wrote %q, want a line of write_failed with the file of the tables", got)
	}
	if err := s.log.Close(); err != nil {
		t.Errorf("close the Log Layer: %v", err)
	}
	if err := s.machine.Close(); !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) {
		t.Errorf("close the State Machine = %v, want an error with %v and %v", err, errDisk, diskerr.ErrWriteFailed)
	}
	if n := len(stopped); n != 0 {
		t.Errorf("the process stopped %d times, want 1", 1+n)
	}
	if n := failed.Load(); n != 1 {
		t.Errorf("the disk failed %d writes, want 1: the layer tried the failed write again", n)
	}
}

// A checkpoint while the storage runs that cannot be made durable stops the
// process with write_failed, and failed receives the error of the stop. The
// WAL keeps the entries, and the next storage applies them again.
func TestStorageStopsWhenACheckpointWhileItRunsFails(t *testing.T) {
	errDisk := errors.New("the disk failed")
	h, buf, codes := testHalter()
	dir := filepath.Join(t.TempDir(), "data")
	checkpointFile := filepath.Join(dir, stateDir, "checkpoint.meta.tmp")
	var failing atomic.Bool
	fsys := vfs.NewFault(vfs.OS{}, func(class vfs.Class, path string) error {
		if failing.Load() && class == vfs.ClassSync && path == checkpointFile {
			return errDisk
		}
		return nil
	})
	entries, size := sizedEntries(t, 4)
	s, err := openSized(t.Context(), fsys, config.Config{DataDir: dir}, clock.Real{}, h, sizes{checkpoint: 4 * size})
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	failing.Store(true)
	applyEach(t, s, entries)
	stopErr := <-s.failed
	if !errors.Is(stopErr, errDisk) || !errors.Is(stopErr, diskerr.ErrWriteFailed) {
		t.Errorf("failed received %v, want an error with %v and %v", stopErr, errDisk, diskerr.ErrWriteFailed)
	}
	if got := *codes; len(got) != 1 || got[0] != 1 {
		t.Errorf("the exit codes are %v, want [1]", got)
	}
	if !strings.Contains(buf.String(), `"event":"write_failed"`) {
		t.Errorf("the stop wrote %q, want a line of write_failed", buf.String())
	}
	if err := s.close(true); !errors.Is(err, errDisk) {
		t.Errorf("close after the stop = %v, want an error with %v", err, errDisk)
	}

	failing.Store(false)
	s, err = openSized(t.Context(), fsys, config.Config{DataDir: dir}, clock.Real{}, h, sizes{checkpoint: 4 * size})
	if err != nil {
		t.Fatalf("open the storage again: %v", err)
	}
	<-s.machine.Views().Wait(s.log.CommittedLSN())
	got, err := s.machine.Digest()
	if err != nil {
		t.Fatalf("digest of the state: %v", err)
	}
	if want := digestOf(t, entries); got != want {
		t.Errorf("the state after the restart has the digest %s, want %s", got, want)
	}
	if err := s.close(true); err != nil {
		t.Fatalf("close the storage again: %v", err)
	}
}
