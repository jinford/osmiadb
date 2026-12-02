package server

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/config"
	"github.com/osmiadb/osmia/internal/halt"
	"github.com/osmiadb/osmia/internal/logging"
	"github.com/osmiadb/osmia/internal/loglayer/wal"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/vfs"
)

// Close of the storage writes out every entry that the Log Layer received,
// also the entries whose commit nobody waited for. A WAL that opens after
// close has all of them as committed.
func TestStorageCloseWritesOutTheEntriesThatWait(t *testing.T) {
	h, _, _ := testHalter()
	dir := filepath.Join(t.TempDir(), "data")
	s, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, clock.Real{}, h)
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
	s, err = openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, clock.Real{}, h)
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
	s, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir, InMemory: true}, clock.Real{}, h)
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
	s, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: filepath.Join(t.TempDir(), "data")}, clock.Real{}, h)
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
	first, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, clock.Real{}, h)
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	t.Cleanup(func() {
		if err := first.close(true); err != nil {
			t.Errorf("close the storage: %v", err)
		}
	})
	// The WAL of the first storage holds the lock of the directory.
	_, err = openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, clock.Real{}, h)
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
	s, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, clock.Real{}, h)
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
	_, err = openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, clock.Real{}, h)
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
			s, err := openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, clock.Real{}, h)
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

			s, err = openStorage(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, clock.Real{}, h)
			if err != nil {
				t.Fatalf("open the storage again: %v", err)
			}
			if checkpoint && s.saved != n {
				t.Errorf("the next storage starts at LSN %d, want the checkpoint at LSN %d", s.saved, n)
			}
			appendCommitted(t, s, n, n+1)
			if err := s.close(checkpoint); err != nil {
				t.Fatalf("close the storage again: %v", err)
			}
			m, err := statemachine.Open(vfs.OS{}, filepath.Join(dir, stateDir), statemachine.Options{Clock: clock.Real{}})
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

// sizedEntries returns n entries of the same size, each with one put, and
// that size.
func sizedEntries(t *testing.T, n int) ([][]byte, int64) {
	t.Helper()
	out := make([][]byte, n)
	for i := range n {
		data, err := statemachine.EncodeEntry(statemachine.Entry{
			LeaderTime: time.Unix(int64(1_700_000_000+i), 0),
			Effects:    []statemachine.Effect{statemachine.TablePut{Key: fmt.Appendf(nil, "k%03d", i), Value: bytes.Repeat([]byte("v"), 100)}},
		})
		if err != nil {
			t.Fatalf("encode entry %d: %v", i, err)
		}
		if i > 0 && len(data) != len(out[0]) {
			t.Fatalf("entry %d has %d bytes, and entry 0 has %d", i, len(data), len(out[0]))
		}
		out[i] = data
	}
	return out, int64(len(out[0]))
}

// applyEach appends each entry to the storage s, and waits until the State
// Machine applied it, before it appends the next one. So the WAL writes each
// entry in a frame of its own.
func applyEach(t *testing.T, s *storage, entries [][]byte) {
	t.Helper()
	for _, data := range entries {
		lsn, err := s.log.Append(t.Context(), data)
		if err != nil {
			t.Fatalf("append an entry: %v", err)
		}
		if err := s.log.WaitCommitted(t.Context(), lsn); err != nil {
			t.Fatalf("wait for the commit of LSN %d: %v", lsn, err)
		}
		<-s.machine.Views().Wait(lsn)
	}
}

// walFiles returns the first LSN of each segment in the WAL directory dir,
// and whether dir holds the snapshot file.
func walFiles(t *testing.T, dir string) ([]statemachine.LSN, bool) {
	t.Helper()
	names, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("list the WAL directory: %v", err)
	}
	var firsts []statemachine.LSN
	snapshot := false
	for _, e := range names {
		if e.Name() == "snapshot" {
			snapshot = true
		}
		if digits, ok := strings.CutSuffix(e.Name(), ".wal"); ok {
			n, err := strconv.ParseUint(digits, 10, 64)
			if err != nil {
				t.Fatalf("the WAL segment %s has no LSN in its name: %v", e.Name(), err)
			}
			firsts = append(firsts, statemachine.LSN(n))
		}
	}
	return firsts, snapshot
}

// While the storage runs, the State Machine makes a checkpoint when the
// entries that it applied after the last one reach the set amount, and the
// WAL drops the segments whose entries are all in the checkpoint. The amount
// then counts again from zero. The next storage starts at the last
// checkpoint, and has every entry.
func TestStorageMakesACheckpointAfterTheSetAmountOfEntries(t *testing.T) {
	h, _, codes := testHalter()
	dir := filepath.Join(t.TempDir(), "data")
	entries, size := sizedEntries(t, 10)
	// Each entry is a frame, and each frame starts a new segment. The
	// fourth entry reaches the amount, and so does the eighth.
	s, err := openSized(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, clock.Real{}, h, sizes{checkpoint: 4 * size, segment: 1})
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	applyEach(t, s, entries[:3])
	if _, snapshot := walFiles(t, filepath.Join(dir, walDir)); snapshot {
		t.Errorf("the WAL has a snapshot file after 3 entries, under the amount of 4 entries")
	}
	// The apply of the fifth entry follows the checkpoint at the fourth.
	applyEach(t, s, entries[3:5])
	firsts, snapshot := walFiles(t, filepath.Join(dir, walDir))
	if !snapshot {
		t.Errorf("the WAL has no snapshot file after 5 entries, over the amount of 4 entries")
	}
	if len(firsts) == 0 || firsts[0] < 4 {
		t.Errorf("the WAL segments start at the LSNs %v after the checkpoint at LSN 4, want no segment before LSN 4", firsts)
	}
	applyEach(t, s, entries[5:9])
	if err := s.close(false); err != nil {
		t.Fatalf("close the storage: %v", err)
	}
	if s.saved != 8 {
		t.Errorf("the last snapshot in the WAL is at LSN %d, want the checkpoint at LSN 8", s.saved)
	}
	if firsts, _ := walFiles(t, filepath.Join(dir, walDir)); len(firsts) == 0 || firsts[0] < 8 {
		t.Errorf("the WAL segments start at the LSNs %v after the checkpoint at LSN 8, want no segment before LSN 8", firsts)
	}

	s, err = openSized(t.Context(), vfs.OS{}, config.Config{DataDir: dir}, clock.Real{}, h, sizes{checkpoint: 4 * size, segment: 1})
	if err != nil {
		t.Fatalf("open the storage again: %v", err)
	}
	applyEach(t, s, entries[9:])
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
	if len(*codes) != 0 {
		t.Errorf("the process stopped with the exit codes %v", *codes)
	}
}

// digestOf returns the state digest of a State Machine that applied the
// entries from the empty state.
func digestOf(t *testing.T, entries [][]byte) statemachine.Digest {
	t.Helper()
	m, err := statemachine.Open(vfs.NewMem(), stateDir, statemachine.Options{Clock: clock.Real{}})
	if err != nil {
		t.Fatalf("open a state machine in memory: %v", err)
	}
	for i, data := range entries {
		if err := m.Apply(statemachine.LSN(i+1), data); err != nil {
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

// With --in-memory, the storage makes the checkpoints too, and the Log Layer
// in memory drops the entries up to each one.
func TestStorageInMemoryMakesACheckpointAfterTheSetAmountOfEntries(t *testing.T) {
	h, _, codes := testHalter()
	entries, size := sizedEntries(t, 6)
	s, err := openSized(t.Context(), vfs.OS{}, config.Config{InMemory: true}, clock.Real{}, h, sizes{checkpoint: 4 * size})
	if err != nil {
		t.Fatalf("open the storage: %v", err)
	}
	applyEach(t, s, entries)
	got, err := s.machine.Digest()
	if err != nil {
		t.Fatalf("digest of the state: %v", err)
	}
	if err := s.close(true); err != nil {
		t.Fatalf("close the storage: %v", err)
	}
	if s.saved != 4 {
		t.Errorf("the last snapshot in the log layer is at LSN %d, want the checkpoint at LSN 4", s.saved)
	}
	if want := digestOf(t, entries); got != want {
		t.Errorf("the state has the digest %s, want %s", got, want)
	}
	if len(*codes) != 0 {
		t.Errorf("the process stopped with the exit codes %v", *codes)
	}
}
