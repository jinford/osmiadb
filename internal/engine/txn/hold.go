package txn

import "github.com/osmiadb/osmia/internal/testport"

// faultBatchHold is the disk fault that holds one batch between its reads
// and the check of its conflicts, as a batch whose reads are slow would. A
// test holds a batch there, commits another batch, and then lets the first
// one go on, so that the second commits between the snapshot and the commit
// of the first.
const faultBatchHold = "batch_hold"

// hold waits while the fault faultBatchHold is on, when no other batch waits
// there. So the other batches go on while one waits.
func (l *Leader) hold() {
	if !testport.Enabled || !testport.Fault(testport.Disk, faultBatchHold) || !l.holding.CompareAndSwap(false, true) {
		return
	}
	defer l.holding.Store(false)
	testport.Stall(testport.Disk, faultBatchHold)
}
