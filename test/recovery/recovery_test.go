package recovery_test

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/loglayer/wal"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// walOptions makes segments small, so that the entries fill many segments,
// and a snapshot lets the WAL remove some.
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
func closeWAL(t testing.TB, l loglayer.Log) {
	t.Helper()
	if err := l.Close(); err != nil {
		t.Fatalf("Close the WAL: %v", err)
	}
}

// walSegments returns the first LSN of each segment of the WAL in the
// directory "wal" on disk, in order.
func walSegments(t testing.TB, disk vfs.FS) []statemachine.LSN {
	t.Helper()
	names, err := disk.List("wal")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var firsts []statemachine.LSN
	for _, name := range names {
		digits, ok := strings.CutSuffix(name, ".wal")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(digits, 10, 64)
		if err != nil {
			t.Fatalf("the WAL segment %s has no LSN in its name: %v", name, err)
		}
		firsts = append(firsts, statemachine.LSN(n))
	}
	return firsts
}

// TestRecoversFromTheSnapshotAndTheWAL runs Machines on the WAL, writes a
// snapshot at LSN 20 with a checkpoint, and gives it to the WAL, which then
// keeps only the segments after the checkpoint. After a restart of the WAL,
// each Machine recovers from what the disk holds: a new Machine from the
// snapshot and the entries after it, a Machine behind the snapshot from the
// snapshot too, a Machine with a checkpoint after the snapshot from its
// checkpoint and the entries after that, and the Machine that wrote the
// snapshot from its last checkpoint. Each one builds the state digest of a
// replay of every entry from the empty state.
func TestRecoversFromTheSnapshotAndTheWAL(t *testing.T) {
	const snapAt, behindAt, aheadAt, last = 20, 10, 25, 40
	all := entries(t, last)
	disk := vfs.NewMem()
	l := openWAL(t, disk)

	appendCommitted(t, l, all[:snapAt]...)
	behind := openMachine(t, disk, "behind")
	runTo(t, l, behind, behindAt)
	closeMachine(t, behind)
	live := openMachine(t, disk, "live")
	runTo(t, l, live, snapAt)
	snap, err := live.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.LSN != snapAt {
		t.Fatalf("the snapshot is at LSN %d, want LSN %d", snap.LSN, snapAt)
	}
	appendCommitted(t, l, all[snapAt:]...)
	ahead := openMachine(t, disk, "ahead")
	runTo(t, l, ahead, aheadAt)
	closeMachine(t, ahead)
	runTo(t, l, live, last)

	// The reference: a replay of the whole WAL, from the empty state, before
	// the WAL drops any entry.
	ref := openMachine(t, disk, "reference")
	if restored := runTo(t, l, ref, last); len(restored) != 0 {
		t.Fatalf("the replay of the whole WAL restored the snapshots at %v, want none", restored)
	}
	want := digestOf(t, ref)
	closeMachine(t, ref)
	if got := digestOf(t, live); got != want {
		t.Fatalf("the Machine that applied each entry once has the digest %s, and the replay of the whole WAL has %s", got, want)
	}

	before := walSegments(t, disk)
	if err := l.SaveSnapshot(snap); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	after := walSegments(t, disk)
	if len(after) == len(before) {
		t.Fatalf("the WAL kept every segment %v after the snapshot at LSN %d", after, snapAt)
	}
	// The first segment that the WAL keeps holds the entry after the
	// snapshot, so every entry after the checkpoint stays in the WAL.
	if after[0] > snapAt+1 || (len(after) > 1 && after[1] <= snapAt+1) {
		t.Errorf("after the snapshot at LSN %d, the WAL has the segments that start at %v, want the first one to hold LSN %d", snapAt, after, snapAt+1)
	}
	closeMachine(t, live)
	closeWAL(t, l)

	l = openWAL(t, disk)
	defer closeWAL(t, l)
	cases := []struct {
		name string
		dir  string
		// from is the LSN that the Machine starts at after Open.
		from statemachine.LSN
		// restores says that the Log Layer passes the snapshot.
		restores bool
	}{
		{"a new state machine", "new", 0, true},
		{"a state machine with a checkpoint before the snapshot", "behind", behindAt, true},
		{"a state machine with a checkpoint after the snapshot", "ahead", aheadAt, false},
		{"the state machine that wrote the snapshot", "live", last, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := openMachine(t, disk, c.dir)
			defer closeMachine(t, m)
			if m.AppliedLSN() != c.from {
				t.Fatalf("Open started at LSN %d, want LSN %d", m.AppliedLSN(), c.from)
			}
			var wantRestored []statemachine.LSN
			if c.restores {
				wantRestored = []statemachine.LSN{snapAt}
			}
			if restored := runTo(t, l, m, last); !slices.Equal(restored, wantRestored) {
				t.Errorf("the Machine restored the snapshots at the LSNs %v, want %v", restored, wantRestored)
			}
			if got := digestOf(t, m); got != want {
				t.Errorf("the recovered state has the digest %s, and the replay of the whole WAL has %s", got, want)
			}
		})
	}
	if _, err := disk.Stat(filepath.Join("new", "checkpoint.meta")); err != nil {
		t.Errorf("the new state machine has no checkpoint file after the restore: %v", err)
	}
}
