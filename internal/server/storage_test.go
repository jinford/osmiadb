package server

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jinford/osmiadb/internal/config"
	"github.com/jinford/osmiadb/internal/halt"
	"github.com/jinford/osmiadb/internal/logging"
	"github.com/jinford/osmiadb/internal/loglayer/wal"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// Close of the storage writes out every entry that the Log Layer received,
// also the entries whose commit nobody waited for. A WAL that opens after
// close has all of them as committed.
func TestStorageCloseWritesOutTheEntriesThatWait(t *testing.T) {
	h, _, _ := testHalter()
	dir := filepath.Join(t.TempDir(), "data")
	s, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, h)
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
	if err := s.close(true); err != nil {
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
	s, err = openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, h)
	if err != nil {
		t.Fatalf("open the storage again: %v", err)
	}
	if err := s.close(true); err != nil {
		t.Fatalf("close the storage again: %v", err)
	}
}

// With --in-memory, the storage writes nothing to the data directory.
func TestStorageInMemoryWritesNoDataDirectory(t *testing.T) {
	h, _, _ := testHalter()
	dir := filepath.Join(t.TempDir(), "data")
	s, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir, InMemory: true}, h)
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	if err := s.close(true); err != nil {
		t.Fatalf("close the storage: %v", err)
	}
	if _, err := (vfs.OS{}).Stat(dir); err == nil {
		t.Errorf("the storage with --in-memory made the data directory %s", dir)
	}
}

// When the State Machine refuses an entry, the storage stops the process
// through the Halter. failed receives the error of that stop, and close
// returns it.
func TestStorageStopsTheProcessWhenTheStateMachineFails(t *testing.T) {
	h, buf, codes := testHalter()
	s, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: filepath.Join(t.TempDir(), "data")}, h)
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	if _, err := s.log.Append(t.Context(), []byte{0xff}); err != nil {
		t.Fatalf("append an entry that does not decode: %v", err)
	}
	stopErr := <-s.failed
	if _, ok := errors.AsType[*halt.Error](stopErr); !ok {
		t.Errorf("failed received %v, want the *halt.Error of the stop", stopErr)
	}
	if got := *codes; len(got) != 1 || got[0] != 1 {
		t.Errorf("the exit codes are %v, want [1]", got)
	}
	if !strings.Contains(buf.String(), `"level":"error"`) {
		t.Errorf("the stop wrote %q, want an error line", buf.String())
	}
	if err := s.close(true); !errors.Is(err, stopErr) {
		t.Errorf("close after the stop = %v, want the error of the stop", err)
	}
}

// A data directory that cannot be opened for another reason than a failed
// write or corrupted data fails the start, and does not stop the process.
func TestStorageOpenFailureIsAStartupError(t *testing.T) {
	h, _, codes := testHalter()
	dir := filepath.Join(t.TempDir(), "data")
	first, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, h)
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	t.Cleanup(func() {
		if err := first.close(true); err != nil {
			t.Errorf("close the storage: %v", err)
		}
	})
	// The WAL of the first storage holds the lock of the directory.
	_, err = openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, h)
	if _, ok := errors.AsType[*StartupError](err); !ok {
		t.Errorf("open a locked data directory = %v, want a *StartupError", err)
	}
	if got := *codes; len(got) != 0 {
		t.Errorf("the exit codes are %v, want none", got)
	}
}

// A WAL that holds corrupted data stops the process when the storage opens
// it.
func TestStorageOpenStopsTheProcessOnACorruptedWAL(t *testing.T) {
	h, buf, codes := testHalter()
	dir := filepath.Join(t.TempDir(), "data")
	s, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, h)
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	if err := s.close(true); err != nil {
		t.Fatalf("close the storage: %v", err)
	}
	segments, err := filepath.Glob(filepath.Join(dir, walDir, "*.wal"))
	if err != nil || len(segments) == 0 {
		t.Fatalf("find the WAL segments: %v %v", segments, err)
	}
	if err := os.WriteFile(segments[0], bytes.Repeat([]byte{0xab}, 64), 0o600); err != nil {
		t.Fatalf("corrupt the WAL segment: %v", err)
	}
	_, err = openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, h)
	if e, ok := errors.AsType[*halt.Error](err); !ok || e.Event != "data_corrupted" {
		t.Errorf("open a corrupted WAL = %v, want the *halt.Error of data_corrupted", err)
	}
	if got := *codes; len(got) != 1 || got[0] != 1 {
		t.Errorf("the exit codes are %v, want [1]", got)
	}
	if !strings.Contains(buf.String(), `"event":"data_corrupted"`) {
		t.Errorf("the stop wrote %q, want a line of data_corrupted", buf.String())
	}
}

// testHalter returns a Halter whose exit function records the codes instead
// of ending the process, the buffer of its lines, and the codes.
func testHalter() (*halt.Halter, *bytes.Buffer, *[]int) {
	var buf bytes.Buffer
	var codes []int
	return halt.New(logging.New(&buf, slog.LevelInfo), func(code int) { codes = append(codes, code) }), &buf, &codes
}

// appendCommitted appends the entries from to to-1 to the storage s, each
// with one put and the leader time i, and waits for their commit.
func appendCommitted(t *testing.T, s *storage, from, to int) {
	t.Helper()
	var last statemachine.LSN
	for i := from; i < to; i++ {
		data, err := statemachine.EncodeEntry(statemachine.Entry{
			LeaderTime: time.Unix(int64(i), 0),
			Effects:    []statemachine.Effect{statemachine.TablePut{Key: fmt.Appendf(nil, "k%d", i), Value: []byte("v")}},
		})
		if err != nil {
			t.Fatalf("encode entry %d: %v", i, err)
		}
		if last, err = s.log.Append(t.Context(), data); err != nil {
			t.Fatalf("append entry %d: %v", i, err)
		}
	}
	if err := s.log.WaitCommitted(t.Context(), last); err != nil {
		t.Fatalf("wait for the commit of LSN %d: %v", last, err)
	}
}

// A close with a checkpoint makes the checkpoint of the State Machine at the
// last committed entry, and saves its snapshot in the WAL. The next storage
// starts at the checkpoint. A close without a checkpoint saves no snapshot.
func TestStorageCloseMakesACheckpoint(t *testing.T) {
	const n = 20
	for _, checkpoint := range []bool{true, false} {
		t.Run(fmt.Sprintf("checkpoint %t", checkpoint), func(t *testing.T) {
			h, _, _ := testHalter()
			dir := filepath.Join(t.TempDir(), "data")
			s, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, h)
			if err != nil {
				t.Fatalf("open the storage: %v", err)
			}
			appendCommitted(t, s, 0, n)
			if err := s.close(checkpoint); err != nil {
				t.Fatalf("close the storage: %v", err)
			}
			_, err = os.Stat(filepath.Join(dir, walDir, "snapshot"))
			if saved := err == nil; saved != checkpoint {
				t.Errorf("the WAL has a snapshot file: %t (%v), want %t", saved, err, checkpoint)
			}
			if _, err := os.Stat(filepath.Join(dir, stateDir, "checkpoint.meta")); err != nil {
				t.Errorf("the state directory has no checkpoint file: %v", err)
			}

			s, err = openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, h)
			if err != nil {
				t.Fatalf("open the storage again: %v", err)
			}
			if checkpoint && s.start != n {
				t.Errorf("the next storage starts at LSN %d, want the checkpoint at LSN %d", s.start, n)
			}
			appendCommitted(t, s, n, n+1)
			if err := s.close(checkpoint); err != nil {
				t.Fatalf("close the storage again: %v", err)
			}
			m, err := statemachine.Open(vfs.OS{}, filepath.Join(dir, stateDir), statemachine.Options{})
			if err != nil {
				t.Fatalf("open the state machine: %v", err)
			}
			defer func() {
				if err := m.Close(); err != nil {
					t.Errorf("close the state machine: %v", err)
				}
			}()
			if checkpoint && m.AppliedLSN() != n+1 {
				t.Errorf("the state machine starts at LSN %d, want the checkpoint at LSN %d", m.AppliedLSN(), n+1)
			}
		})
	}
}
