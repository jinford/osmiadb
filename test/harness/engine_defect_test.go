//go:build osmiatest

package harness_test

import (
	"testing"

	"github.com/osmiadb/osmia/test/harness"
)

// The defects of the storage engine of the Table / State layer. Each breaks
// one invariant of the engine, and the harness reports a violation of that
// invariant under the faults of the completion run. SE-8 and SE-9 need a
// clock that moves a day and two runs of the same calls, which the faults do
// not make: the scale check of the dropped tables and a test of the storage
// engine check them.

// TestRunFaultsReportsAFlushThatRecordsALaterBatch runs crash points with a
// defect of the flush: it writes the applied record of the last batch of the
// engine, also when that batch is in the active memtable. A server applies
// entries while a flush runs, so a crash after such a flush opens a Table /
// State layer that names batches that it does not hold, and the harness
// reports SE-1. The start then applies those entries again, so the state of
// the run is right, and only the check of the opened layer sees the defect.
func TestRunFaultsReportsAFlushThatRecordsALaterBatch(t *testing.T) {
	runDefect(t, "flush_records_a_later_batch", "SE-1", harness.Size{CrashPoints: harness.CompletionSize.CrashPoints})
}

// TestRunFaultsReportsASnapshotThatReadsLaterBatches runs corruptions with a
// defect of the snapshots: a snapshot reads the batches that a Write added
// to its memtables after it. The life with the load in a child process
// holds views of the state while it applies later entries, and the harness
// reports SE-2 when a view reads them.
func TestRunFaultsReportsASnapshotThatReadsLaterBatches(t *testing.T) {
	runDefect(t, "snapshot_reads_later_batches", "SE-2", harness.Size{Corruptions: 48})
}

// TestRunFaultsReportsAMergeThatKeepsAnOlderItem runs kills with a defect of
// the merges: a merge keeps the item of the oldest source of a key. The
// check of the test-only build reads each key before and after each merge,
// finds another value, and stops the DB with bug_detected, which the harness
// reports as SE-3.
func TestRunFaultsReportsAMergeThatKeepsAnOlderItem(t *testing.T) {
	runDefect(t, "merge_keeps_older_item", "SE-3", harness.Size{Kills: 12})
}

// TestRunFaultsReportsASlicePastItsFile runs kills with a defect of the new
// data files: each gets a slice that reaches one key past its largest key.
// The check of the runs of the test-only build reads the keys of the files
// after a merge, and stops the DB, which the harness reports as SE-4.
func TestRunFaultsReportsASlicePastItsFile(t *testing.T) {
	runDefect(t, "slice_past_its_file", "SE-4", harness.Size{Kills: 12})
}

// TestRunFaultsReportsFilesThatStayAfterTheirState runs kills with a defect
// of the removal of the files: the engine does not remove a data file that
// no state keeps. The check of the names of the test-only build after the
// next step finds the file, and stops the DB, which the harness reports as
// SE-5.
func TestRunFaultsReportsFilesThatStayAfterTheirState(t *testing.T) {
	runDefect(t, "files_stay_after_their_state", "SE-5", harness.Size{Kills: 12})
}

// TestRunFaultsReportsAReadThatSkipsChecksums runs corruptions with a defect
// of the reads of the data files: a read of a block does not check its
// checksum. A changed bit of a value in a data file then reaches a Query,
// which reads other rows than before the change, and the harness reports
// SE-6. One corruption in eight changes a bit of a data file of the storage
// engine, and about one of those in five lands in a block that a Query
// returns.
func TestRunFaultsReportsAReadThatSkipsChecksums(t *testing.T) {
	runDefect(t, "read_skips_checksums", "SE-6", harness.Size{Corruptions: 480})
}

// TestRunFaultsReportsAReferenceToAMissingValueFile runs clock jumps with a
// defect of the large values: each value reference that a step writes names
// a value file that the state does not hold. The load of a server writes
// large values, the engine moves them into value files, and the check of
// the references of the test-only build stops the DB, which the harness
// reports as SE-7.
func TestRunFaultsReportsAReferenceToAMissingValueFile(t *testing.T) {
	runDefect(t, "ref_to_missing_value_file", "SE-7", harness.Size{ClockJumps: 36})
}

// TestRunFaultsReportsADiskThatKeepsNoFailure runs write failures with a
// defect of the disk of the storage engine: it takes a failed operation as
// one that did not fail. After a failed write of a file of the engine, the
// engine writes again, and the harness reports SE-10. Three write failures
// in eight fail an operation of a file of the engine on a server, and a
// part of them is followed by another write of the engine.
func TestRunFaultsReportsADiskThatKeepsNoFailure(t *testing.T) {
	runDefect(t, "disk_keeps_no_failure", "SE-10", harness.Size{WriteFailures: 48})
}

// TestRunFaultsReportsABoundOfTheRawBytes runs kills with a defect of the
// bound of a step: it counts only the raw bytes of the input, with no
// overhead of an item or of a file. The check of the test-only build finds
// a step that wrote more than its bound, and stops the DB, which the harness
// reports as SE-11.
func TestRunFaultsReportsABoundOfTheRawBytes(t *testing.T) {
	runDefect(t, "bound_of_raw_bytes", "SE-11", harness.Size{Kills: 12})
}
