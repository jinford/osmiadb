package recovery_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/journal"
	"github.com/osmiadb/osmia/internal/journal/wal"
	"github.com/osmiadb/osmia/internal/storage/statemachine"
)

// walOptions makes segments small, so that the entries fill many segments,
// and a checkpoint lets the WAL remove some.
var walOptions = wal.Options{SegmentSize: 256}

// openWAL opens the WAL in the directory "wal" on disk.
func openWAL(t testing.TB, disk vfs.FS) *wal.Log {
	t.Helper()
	l, err := wal.Open(disk, "wal", walOptions)
	if err != nil {
		t.Fatalf("open the WAL: %v", err)
	}
	return l
}

// closeWAL closes l, and fails the test on an error.
func closeWAL(t testing.TB, l journal.Log) {
	t.Helper()
	if err := l.Close(); err != nil {
		t.Fatalf("Close the WAL: %v", err)
	}
}

// walSegments returns the first LSN of each segment of the WAL in the
// directory "wal" on disk, in order.
func walSegments(t testing.TB, disk vfs.FS) []logentry.LSN {
	t.Helper()
	names, err := disk.List("wal")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var firsts []logentry.LSN
	for _, name := range names {
		digits, ok := strings.CutSuffix(name, ".wal")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(digits, 10, 64)
		if err != nil {
			t.Fatalf("the WAL segment %s has no LSN in its name: %v", name, err)
		}
		firsts = append(firsts, logentry.LSN(n))
	}
	return firsts
}

// checkpoint makes a checkpoint of m, and passes its LSN to l, as a node
// does.
func checkpoint(t testing.TB, l journal.Log, m *statemachine.Machine) {
	t.Helper()
	if err := m.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	if err := l.Checkpointed(m.AppliedLSN()); err != nil {
		t.Fatalf("Checkpointed: %v", err)
	}
}

// TestRecoversFromTheCheckpointAndTheWAL runs Machines on the WAL, makes a
// checkpoint at LSN 20 of one of them, and passes it to the WAL, which then
// keeps only the segments after the checkpoint. After a restart of the WAL,
// each Machine whose state is at the checkpoint or after it recovers from
// its own checkpoint and the entries after it, and builds the state digest of
// a replay of every entry from the empty state. A Machine whose state is
// before the checkpoint does not recover: the WAL fails with corrupted data,
// because such a state lost what the checkpoint made durable.
func TestRecoversFromTheCheckpointAndTheWAL(t *testing.T) {
	const checkpointAt, behindAt, last = 20, 10, 40
	all := entries(t, last)
	disk := vfs.NewMem()
	l := openWAL(t, disk)

	appendCommitted(t, l, all[:checkpointAt]...)
	behind := openMachine(t, disk, "behind")
	runTo(t, l, behind, behindAt)
	closeMachine(t, behind)
	live := openMachine(t, disk, "live")
	runTo(t, l, live, checkpointAt)

	// The reference: a replay of the whole WAL, from the empty state, before
	// the WAL drops any entry.
	appendCommitted(t, l, all[checkpointAt:]...)
	ref := openMachine(t, disk, "reference")
	runTo(t, l, ref, last)
	want := digestOf(t, ref)
	closeMachine(t, ref)

	before := walSegments(t, disk)
	checkpoint(t, l, live)
	after := walSegments(t, disk)
	if len(after) == len(before) {
		t.Fatalf("the WAL kept every segment %v after the checkpoint at LSN %d", after, checkpointAt)
	}
	// The first segment that the WAL keeps holds the entry after the
	// checkpoint, so every entry after the checkpoint stays in the WAL.
	if after[0] > checkpointAt+1 || (len(after) > 1 && after[1] <= checkpointAt+1) {
		t.Errorf("after the checkpoint at LSN %d, the WAL has the segments that start at %v, want the first one to hold LSN %d", checkpointAt, after, checkpointAt+1)
	}
	runTo(t, l, live, last)
	if got := digestOf(t, live); got != want {
		t.Fatalf("the Machine that applied each entry once has the digest %s, and the replay of the whole WAL has %s", got, want)
	}
	closeMachine(t, live)
	closeWAL(t, l)

	l = openWAL(t, disk)
	defer closeWAL(t, l)
	cases := []struct {
		name string
		dir  string
		// from is the LSN that the Machine starts at after Open.
		from logentry.LSN
		// recovers says that the WAL has the entries after from.
		recovers bool
	}{
		{"a new state machine", "new", 0, false},
		{"a state machine with a checkpoint before the checkpoint of the WAL", "behind", behindAt, false},
		{"the state machine that made the checkpoint", "live", last, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := openMachine(t, disk, c.dir)
			defer closeMachine(t, m)
			if m.AppliedLSN() != c.from {
				t.Fatalf("Open started at LSN %d, want LSN %d", m.AppliedLSN(), c.from)
			}
			err := tryRunTo(t.Context(), l, m, last)
			if !c.recovers {
				if !errors.Is(err, journal.ErrDataCorrupted) {
					t.Errorf("Run = %v, want an error of corrupted data", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := digestOf(t, m); got != want {
				t.Errorf("the recovered state has the digest %s, and the replay of the whole WAL has %s", got, want)
			}
		})
	}
}
