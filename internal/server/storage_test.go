package server

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jinford/osmiadb/internal/config"
	"github.com/jinford/osmiadb/internal/logging"
	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/loglayer/wal"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// Close of the storage writes out every entry that the Log Layer received,
// also the entries whose commit nobody waited for. A WAL that opens after
// close has all of them as committed.
func TestStorageCloseWritesOutTheEntriesThatWait(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s, err := openStorage(config.Config{DataDir: dir})
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	const n = 50
	for i := range n {
		data, err := statemachine.EncodeEntry(statemachine.Entry{
			LeaderTime: time.Unix(int64(i), 0),
			Effects:    []statemachine.Effect{statemachine.TablePut{Key: fmt.Appendf(nil, "k%d", i), Value: []byte("v")}},
		})
		if err != nil {
			t.Fatalf("encode entry %d: %v", i, err)
		}
		if _, err := s.log.Append(t.Context(), data); err != nil {
			t.Fatalf("append entry %d: %v", i, err)
		}
	}
	if err := s.close(); err != nil {
		t.Fatalf("close the storage: %v", err)
	}

	l, err := wal.Open(vfs.OS{}, filepath.Join(dir, walDir), wal.Options{})
	if err != nil {
		t.Fatalf("open the WAL after close: %v", err)
	}
	if got := l.CommittedLSN(); got != n {
		t.Errorf("the WAL after close has the entries up to LSN %d, want %d", got, n)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("close the WAL: %v", err)
	}

	// The next storage on the same data directory passes the entries to its
	// State Machine again, and closes without a failure.
	s, err = openStorage(config.Config{DataDir: dir})
	if err != nil {
		t.Fatalf("open the storage again: %v", err)
	}
	if err := s.close(); err != nil {
		t.Fatalf("close the storage again: %v", err)
	}
}

// With --in-memory, the storage writes nothing to the data directory.
func TestStorageInMemoryWritesNoDataDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s, err := openStorage(config.Config{DataDir: dir, InMemory: true})
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	if err := s.close(); err != nil {
		t.Fatalf("close the storage: %v", err)
	}
	if _, err := (vfs.OS{}).Stat(dir); err == nil {
		t.Errorf("the storage with --in-memory made the data directory %s", dir)
	}
}

// When the State Machine fails on an entry, the storage reports the failure
// on failed, and close returns it.
func TestStorageReportsAFailureOfTheStateMachine(t *testing.T) {
	s, err := openStorage(config.Config{DataDir: filepath.Join(t.TempDir(), "data")})
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	if _, err := s.log.Append(t.Context(), []byte{0xff}); err != nil {
		t.Fatalf("append an entry that does not decode: %v", err)
	}
	select {
	case err := <-s.failed:
		if err == nil {
			t.Error("the storage reported a nil failure")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the storage reported no failure of the state machine")
	}
	if err := s.close(); err == nil {
		t.Error("close after a failure of the state machine returned nil")
	}
}

// The line of a failure of the storage tells corrupted data, a failed write,
// and a defect apart.
func TestStorageFailedWritesTheLineOfTheKind(t *testing.T) {
	for want, err := range map[string]error{
		"data_corrupted": fmt.Errorf("read: %w", loglayer.ErrDataCorrupted),
		"write_failed":   fmt.Errorf("sync: %w", loglayer.ErrWriteFailed),
		"bug_detected":   errors.New("other"),
	} {
		var buf bytes.Buffer
		st := newState(Deps{Logger: logging.New(&buf, slog.LevelInfo)})
		if got := st.storageFailed(t.Context(), err); !errors.Is(got, err) {
			t.Errorf("storageFailed(%v) = %v, want an error with it in the chain", err, got)
		}
		if !strings.Contains(buf.String(), `"event":"`+want+`"`) {
			t.Errorf("storageFailed(%v) wrote %q, want a line of %s", err, buf.String(), want)
		}
	}
}
