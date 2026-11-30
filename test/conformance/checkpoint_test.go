package conformance

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/loglayer/wal"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/vfs"
)

// The server keeps the WAL in the directory wal of the data directory, and
// the State Machine in the directory state.
const (
	walDir   = "wal"
	stateDir = "state"
)

// checkpointEntries returns n entries. The first one starts the catalog, as
// the first start of a server does, so a server that starts on them appends
// no entry. Each other entry has one put and one event of a stream.
func checkpointEntries(t *testing.T, n int) [][]byte {
	t.Helper()
	effects, err := catalog.Bootstrap()
	if err != nil {
		t.Fatalf("the effects of the catalog: %v", err)
	}
	first, err := statemachine.EncodeEntry(statemachine.Entry{LeaderTime: time.Unix(1_700_000_000, 0), Effects: effects})
	if err != nil {
		t.Fatalf("encode the entry of the catalog: %v", err)
	}
	out := [][]byte{first}
	for i := range n - 1 {
		data, err := statemachine.EncodeEntry(statemachine.Entry{
			LeaderTime: time.Unix(int64(1_700_000_001+i), 0),
			Effects: []statemachine.Effect{
				statemachine.TablePut{Key: fmt.Appendf(nil, "k%03d", i), Value: fmt.Appendf(nil, "v%d", i)},
				statemachine.StreamAppend{Stream: 1, Position: uint64(i), Events: [][]byte{fmt.Appendf(nil, "e%d", i)}},
			},
		})
		if err != nil {
			t.Fatalf("encode entry %d: %v", i+2, err)
		}
		out = append(out, data)
	}
	return out
}

// writeWAL commits the entries to the WAL of the data directory dir, as a
// server would before it stops with no time to apply them.
func writeWAL(t *testing.T, dir string, entries [][]byte) {
	t.Helper()
	l, err := wal.Open(vfs.OS{}, filepath.Join(dir, walDir), wal.Options{})
	if err != nil {
		t.Fatalf("open the WAL: %v", err)
	}
	var last statemachine.LSN
	for _, e := range entries {
		if last, err = l.Append(t.Context(), e); err != nil {
			t.Fatalf("append an entry to the WAL: %v", err)
		}
	}
	if err := l.WaitCommitted(t.Context(), last); err != nil {
		t.Fatalf("wait for the commit of LSN %d: %v", last, err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("close the WAL: %v", err)
	}
}

// wantDigest returns the state digest of a State Machine that applied the
// entries.
func wantDigest(t *testing.T, entries [][]byte) statemachine.Digest {
	t.Helper()
	m, err := statemachine.Open(vfs.NewMem(), stateDir, statemachine.Options{})
	if err != nil {
		t.Fatalf("open a state machine in memory: %v", err)
	}
	for i, e := range entries {
		if err := m.Apply(statemachine.LSN(i+1), e); err != nil {
			t.Fatalf("apply the entry at LSN %d: %v", i+1, err)
		}
	}
	d, err := m.Digest()
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("close the state machine: %v", err)
	}
	return d
}

// checkpointState checks that the data directory dir has the checkpoint
// file of the State Machine and the snapshot file of the WAL. It returns the
// LSN at which the State Machine starts, and its state digest.
func checkpointState(t *testing.T, dir string) (statemachine.LSN, statemachine.Digest) {
	t.Helper()
	for _, name := range []string{filepath.Join(stateDir, "checkpoint.meta"), filepath.Join(walDir, "snapshot")} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("the data directory has no %s after the stop: %v", name, err)
		}
	}
	m, err := statemachine.Open(vfs.OS{}, filepath.Join(dir, stateDir), statemachine.Options{})
	if err != nil {
		t.Fatalf("open the state machine of the data directory: %v", err)
	}
	defer func() {
		if err := m.Close(); err != nil {
			t.Fatalf("close the state machine of the data directory: %v", err)
		}
	}()
	d, err := m.Digest()
	if err != nil {
		t.Fatalf("digest of the state machine of the data directory: %v", err)
	}
	return m.AppliedLSN(), d
}

// After SIGTERM, the server makes a checkpoint of the State Machine at the
// last committed entry, and saves its snapshot in the WAL, so the WAL keeps
// only the segments after the checkpoint. The next server starts at the
// checkpoint, and has the same state.
func TestShutdownMakesACheckpoint(t *testing.T) {
	parallel(t)
	const n = 30
	dir := t.TempDir()
	entries := checkpointEntries(t, n)
	writeWAL(t, dir, entries)
	want := wantDigest(t, entries)

	for i := range 2 {
		s := startDiskServer(t, []string{"--data-dir", dir}, nil)
		stopDiskServer(t, s)
		lsn, got := checkpointState(t, dir)
		if lsn != n {
			t.Errorf("stop %d: the checkpoint is at LSN %d, want the last committed LSN %d", i+1, lsn, n)
		}
		if got != want {
			t.Errorf("stop %d: the state digest is %s, want %s", i+1, got, want)
		}
	}
	t.Logf("covers server_flag --data-dir")
}
