//go:build osmiatest

package harness_test

import (
	"syscall"
	"testing"

	"github.com/jinford/osmiadb/test/harness"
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
