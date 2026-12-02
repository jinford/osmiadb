package statemachine_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/stream"
	"github.com/osmiadb/osmia/internal/vfs"
)

// checkpointFile is the checkpoint file of the Machine in the directory
// "state".
var checkpointFile = filepath.Join("state", "checkpoint.meta")

// openDir opens the Machine in the directory "state" on fsys. It closes the
// Machine at the end of the test, unless the test closed it.
func openDir(t *testing.T, fsys vfs.FS) *statemachine.Machine {
	t.Helper()
	m, err := statemachine.Open(fsys, "state", statemachine.Options{Clock: clock.Real{}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		// A test that closes the Machine itself makes this Close fail
		// with ErrClosed of both layers.
		if err := m.Close(); err != nil && (!errors.Is(err, kv.ErrClosed) || !errors.Is(err, stream.ErrClosed)) {
			t.Errorf("Close: %v", err)
		}
	})
	return m
}

// mustClose closes m, and fails the test on an error.
func mustClose(t *testing.T, m *statemachine.Machine) {
	t.Helper()
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// readFile returns the data of the file at name.
func readFile(t *testing.T, fsys vfs.FS, name string) []byte {
	t.Helper()
	data, err := vfs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", name, err)
	}
	return data
}

// writeFile replaces the file at name with data.
func writeFile(t *testing.T, fsys vfs.FS, name string, data []byte) {
	t.Helper()
	if err := fsys.Remove(name); err != nil {
		t.Fatalf("Remove(%s): %v", name, err)
	}
	f, err := fsys.Create(name)
	if err != nil {
		t.Fatalf("Create(%s): %v", name, err)
	}
	if _, err := f.WriteAt(data, 0); err != nil {
		t.Fatalf("WriteAt(%s): %v", name, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close(%s): %v", name, err)
	}
}

// TestOpenStartsAtTheLastCheckpointAndCutsTheStreams leaves the directory
// that a crash after a checkpoint can leave: the checkpoint names LSN 2, the
// Table / State layer holds the writes of every entry, and the segments hold
// the events of every entry, and a part of a record. Open starts at the
// checkpoint, with its leader time, and cuts the segments back. The entries
// after the checkpoint then build the state that every entry builds from the
// empty state.
func TestOpenStartsAtTheLastCheckpointAndCutsTheStreams(t *testing.T) {
	fsys := vfs.NewMem()
	m := openDir(t, fsys)
	applyAll(t, m, history[:2]...)
	if err := m.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	atTwo := readFile(t, fsys, checkpointFile)
	applyAll(t, m, history[2:]...)
	mustClose(t, m)
	writeFile(t, fsys, checkpointFile, atTwo)
	names, err := fsys.List(filepath.Join("state", "streams"))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	segs, err := fsys.List(filepath.Join("state", "streams", names[0]))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	last := filepath.Join("state", "streams", names[0], segs[len(segs)-1])
	size := int64(len(readFile(t, fsys, last)))
	f, err := fsys.OpenReadWrite(last)
	if err != nil {
		t.Fatalf("OpenReadWrite: %v", err)
	}
	if _, err := f.WriteAt([]byte{0, 0, 0, 9}, size); err != nil {
		t.Fatalf("WriteAt: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	again := openDir(t, fsys)
	if again.AppliedLSN() != 2 || !again.LeaderTime().Equal(history[1].at) {
		t.Fatalf("Open started at LSN %d with the leader time %s, want LSN 2 and %s", again.AppliedLSN(), again.LeaderTime(), history[1].at)
	}
	applyAll(t, again, history[2:]...)
	if got, want := digest(t, again), digest(t, build(t, history...)); got != want {
		t.Errorf("after the entries after the checkpoint, the state digest is %s, want %s", got, want)
	}
}

// TestOpenRefusesADirectoryThatLostDurableData changes the directory of a
// closed Machine in the ways that only a disk that loses durable data
// leaves. Open fails with ErrDataCorrupted.
func TestOpenRefusesADirectoryThatLostDurableData(t *testing.T) {
	streamDir := filepath.Join("state", "streams", "00000000000000000001")
	cases := []struct {
		name   string
		change func(t *testing.T, fsys *vfs.Mem)
	}{
		{"no checkpoint file next to the layers", func(t *testing.T, fsys *vfs.Mem) {
			if err := fsys.Remove(checkpointFile); err != nil {
				t.Fatalf("Remove: %v", err)
			}
		}},
		{"a checkpoint file that is cut", func(t *testing.T, fsys *vfs.Mem) {
			data := readFile(t, fsys, checkpointFile)
			writeFile(t, fsys, checkpointFile, data[:len(data)-1])
		}},
		{"a checkpoint file with one more byte", func(t *testing.T, fsys *vfs.Mem) {
			writeFile(t, fsys, checkpointFile, append(readFile(t, fsys, checkpointFile), 0))
		}},
		{"a missing stream", func(t *testing.T, fsys *vfs.Mem) {
			if err := vfs.RemoveAll(fsys, streamDir); err != nil {
				t.Fatalf("RemoveAll: %v", err)
			}
		}},
		{"a segment that is shorter", func(t *testing.T, fsys *vfs.Mem) {
			names, err := fsys.List(streamDir)
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			name := filepath.Join(streamDir, names[0])
			data := readFile(t, fsys, name)
			writeFile(t, fsys, name, data[:len(data)-1])
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := vfs.NewMem()
			m := openDir(t, fsys)
			applyAll(t, m, history...)
			mustClose(t, m)
			c.change(t, fsys)
			if _, err := statemachine.Open(fsys, "state", statemachine.Options{Clock: clock.Real{}}); !errors.Is(err, statemachine.ErrDataCorrupted) {
				t.Fatalf("Open returned %v, want an error with %v", err, statemachine.ErrDataCorrupted)
			}
		})
	}
	t.Run("each changed byte of the checkpoint file", func(t *testing.T) {
		fsys := vfs.NewMem()
		m := openDir(t, fsys)
		applyAll(t, m, history...)
		mustClose(t, m)
		good := readFile(t, fsys, checkpointFile)
		for i := range good {
			bad := append([]byte(nil), good...)
			bad[i] ^= 0x10
			writeFile(t, fsys, checkpointFile, bad)
			if _, err := statemachine.Open(fsys, "state", statemachine.Options{Clock: clock.Real{}}); !errors.Is(err, statemachine.ErrDataCorrupted) {
				t.Fatalf("Open with byte %d of %d changed returned %v, want an error with %v", i, len(good), err, statemachine.ErrDataCorrupted)
			}
		}
		writeFile(t, fsys, checkpointFile, good)
		mustClose(t, openDir(t, fsys))
	})
}

// TestOpenRemovesTheFileOfAFailedCheckpoint leaves a part of a checkpoint
// file under the name that Checkpoint writes before the rename. Open ignores
// it and removes it.
func TestOpenRemovesTheFileOfAFailedCheckpoint(t *testing.T) {
	fsys := vfs.NewMem()
	m := openDir(t, fsys)
	applyAll(t, m, history[:2]...)
	mustClose(t, m)
	tmp := checkpointFile + ".tmp"
	f, err := fsys.Create(tmp)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := f.WriteAt([]byte("OSMIA"), 0); err != nil {
		t.Fatalf("WriteAt: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	again := openDir(t, fsys)
	if again.AppliedLSN() != 2 {
		t.Errorf("Open started at LSN %d, want LSN 2", again.AppliedLSN())
	}
	if _, err := fsys.Stat(tmp); err == nil {
		t.Errorf("Open left the file %s", tmp)
	}
}
