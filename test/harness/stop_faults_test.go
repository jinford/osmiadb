//go:build osmiatest

package harness_test

import (
	"strings"
	"syscall"
	"testing"

	"github.com/osmiadb/osmia/test/harness"
)

// TestStopCheckOnFaultsOfTheDisk checks EL-3 for the faults of the disk
// after which the DB stops. Each fault fails one operation on a WAL segment,
// so that a second try of the operation would succeed. The DB stops without
// a second try. The restart rebuilds the state from the WAL, and the history
// check passes on it.
func TestStopCheckOnFaultsOfTheDisk(t *testing.T) {
	// segment returns the fault of the operation op on a WAL segment, after
	// the first after operations of its class. The first writes of a
	// segment make the file, write its header, and rename it. Its first
	// sync is the sync of the header. The later ones are the writes and the
	// syncs of the frames.
	segment := func(op string, after int, errno syscall.Errno) []harness.DiskFault {
		return []harness.DiskFault{{Op: op, File: ".wal", After: after, Errno: errno}}
	}
	cases := []struct {
		name  string
		lives []harness.Life
		want  string
	}{{
		name:  "a failed fsync",
		lives: []harness.Life{{Load: true, Disk: segment(harness.DiskSync, 4, syscall.EIO), Want: "write_failed"}, {}},
		want:  "write_failed",
	}, {
		name:  "a write with an I/O error",
		lives: []harness.Life{{Load: true, Disk: segment(harness.DiskWrite, 7, syscall.EIO), Want: "write_failed"}, {}},
		want:  "write_failed",
	}, {
		name:  "a write on a full disk",
		lives: []harness.Life{{Load: true, Disk: segment(harness.DiskWrite, 7, syscall.ENOSPC), Want: "write_failed"}, {}},
		want:  "write_failed",
	}, {
		name:  "a read with an I/O error while the DB runs",
		lives: []harness.Life{{Load: true, Disk: segment(harness.DiskRead, 3, syscall.EIO), Want: "data_corrupted"}, {}},
		want:  "data_corrupted",
	}, {
		name: "a read with an I/O error when the DB starts",
		lives: []harness.Life{
			{Load: true},
			{Disk: []harness.DiskFault{{Op: harness.DiskRead, File: ".wal", Errno: syscall.EIO}}, Want: "data_corrupted"},
			{},
		},
		want: "data_corrupted",
	}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := runLives(t, c.lives)
			wantStop(t, res, c.want)
			if len(res.Commits) == 0 {
				t.Error("the restart read back no commits")
			}
		})
	}
	if !t.Failed() {
		t.Log("covers invariant EL-3")
	}
}

// TestStopCheckOnFaultsOfTheStorageLayers checks EL-3 for the faults of the
// disk under the State Machine. The State Machine of the life keeps its two
// layers on the disk: the Table / State layer in data files and value files
// that a manifest names, and the Stream layer in segments. Each fault fails
// one operation on the files of one layer. The life writes the layers while
// it applies the entries, syncs them when it closes the State Machine, and
// reads them when it opens the State Machine again. The restart rebuilds the
// state from the WAL, and the history check passes on it.
func TestStopCheckOnFaultsOfTheStorageLayers(t *testing.T) {
	layers := []struct {
		name string
		// file is in the names of the files of the layer.
		file string
		// writes and syncs are the numbers of the writes and of the syncs
		// of the files of the layer that succeed before the one that fails.
		// The open of the empty Table / State layer writes the manifest of
		// the empty state: a create, a write, and a rename, and one sync.
		writes, syncs int
	}{
		{name: "the Table / State layer", file: ".manifest", writes: 3, syncs: 1},
		{name: "the Stream layer", file: ".seg", writes: 2, syncs: 0},
	}
	faults := []struct {
		name  string
		op    string
		after func(writes, syncs int) int
		want  string
	}{
		{"a failed fsync", harness.DiskSync, func(_, s int) int { return s }, "write_failed"},
		{"a write with an I/O error", harness.DiskWrite, func(w, _ int) int { return w }, "write_failed"},
		{"a read with an I/O error", harness.DiskRead, func(int, int) int { return 0 }, "data_corrupted"},
	}
	for _, layer := range layers {
		for _, f := range faults {
			t.Run(layer.name+"/"+f.name, func(t *testing.T) {
				fault := harness.DiskFault{Op: f.op, File: layer.file, After: f.after(layer.writes, layer.syncs), Errno: syscall.EIO}
				res := runLives(t, []harness.Life{
					{Load: true, StateOnDisk: true, Disk: []harness.DiskFault{fault}, Want: f.want},
					{StateOnDisk: true},
				})
				wantStop(t, res, f.want)
				if got := res.Stop.Lines[len(res.Stop.Lines)-1].Text; !strings.Contains(got, layer.file) {
					t.Errorf("the line of the stop is %s, want the error of a file %s in its field error", got, layer.file)
				}
			})
		}
	}
	if !t.Failed() {
		t.Log("covers invariant EL-3")
	}
}
