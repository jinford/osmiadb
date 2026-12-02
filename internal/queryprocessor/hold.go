package queryprocessor

import "github.com/osmiadb/osmia/internal/testkit/testport"

// The disk faults of the hold point between the reads of a batch and the
// check of its conflicts, as a batch whose reads are slow would wait there.
const (
	// faultBatchHold holds one batch. A test holds a batch there, commits
	// another batch, and then lets the first one go on, so that the second
	// commits between the snapshot and the commit of the first.
	faultBatchHold = "batch_hold"
	// faultBatchHoldAll holds every batch. A test holds many batches there,
	// so that they are all in progress at the same time.
	faultBatchHoldAll = "batch_hold_all"
)

// hold waits while the fault faultBatchHoldAll is on. It also waits while
// the fault faultBatchHold is on, when no other batch waits for that fault.
// So the other batches go on while one waits.
func (p *Processor) hold() {
	if !testport.Enabled {
		return
	}
	testport.Stall(testport.Disk, faultBatchHoldAll)
	if !testport.Fault(testport.Disk, faultBatchHold) || !p.holding.CompareAndSwap(false, true) {
		return
	}
	defer p.holding.Store(false)
	testport.Stall(testport.Disk, faultBatchHold)
}
