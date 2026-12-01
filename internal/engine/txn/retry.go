package txn

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/testport"
)

// concurrentRuns is the number of the runs of a batch at the same time as
// the other batches. A batch that conflicts in each of them runs alone when
// it is short, and fails with TX_CONFLICT when it is long.
//
// A run alone holds the token of serial from its snapshot to the append of
// its entry, and its snapshot waits until the last entry is applied. So
// each run alone stops every other commit for about one sync of the WAL.
// The runs again at the same time as the others each read the state with
// the entries that the run before conflicted with, so a batch that met a
// few writes into what it read commits without that stop.
const concurrentRuns = 3

// shortBatch is the limit of the time of a short batch. A batch is short
// when its last run at the same time as the others took less than it. A
// batch that runs alone stops every other commit for the time of its run,
// so the limit keeps that stop within a few syncs of the WAL. A batch of a
// few reads and writes of rows by their primary keys runs in well under a
// millisecond, so it stays short also on a busy server.
const shortBatch = 10 * time.Millisecond

// faultShortBatch is the clock fault that makes the limit of the time of a
// short batch pass at once, so that each batch counts as long.
const faultShortBatch = "short_batch_limit"

// sceneSerialized is the scene of a batch that runs alone, because it
// conflicted in each of its runs at the same time as the other batches.
const sceneSerialized = "batch_serialized"

// sceneRetried is the scene of a batch that runs again at the same time as
// the other batches, because its run before conflicted.
const sceneRetried = "batch_retried"

// shortBatchLimit returns the limit of the time of a short batch.
func shortBatchLimit() time.Duration {
	if testport.Enabled && testport.Fault(testport.Clock, faultShortBatch) {
		return 0
	}
	return shortBatch
}

// conflictError is the failure of the commit of a transaction that
// conflicts. It is errConflict.
type conflictError struct {
	// last is the LSN of the last entry that the leader had appended when
	// it found the conflict. The state at last has the writes of each entry
	// that the transaction conflicted with.
	last statemachine.LSN
	// err is errConflict, or errHistoryLimit when the history dropped an
	// entry after the snapshot of the transaction at its limit.
	err error
}

func (e conflictError) Error() string { return e.err.Error() }

func (e conflictError) Unwrap() error { return e.err }

// runBatch runs the batch b, and commits it. It runs b at the same time as
// the other batches. When b conflicts, it runs b again from a new snapshot,
// up to concurrentRuns runs in all. When b conflicts in each of them, and
// its last run was short, runBatch runs b alone, so that it commits. When
// that run was long, runBatch fails with TX_CONFLICT, and does not stop the
// other commits for the time of a run alone.
func (l *Leader) runBatch(ctx context.Context, b *batchRun) ([]exec.Result, error) {
	results, err := l.runConcurrent(ctx, b)
	for errors.Is(err, errConflict) && b.runs < concurrentRuns {
		testport.Scene(sceneRetried)
		results, err = l.runConcurrent(ctx, b)
	}
	if !errors.Is(err, errConflict) {
		return results, err
	}
	if limit := shortBatchLimit(); b.took >= limit {
		return nil, l.failLong(ctx, b, limit)
	}
	testport.Scene(sceneSerialized)
	return l.runAlone(ctx, *b)
}

// again checks the preconditions of the run of the batch b that conflicted
// on the state view that the next run of b reads. When one does not hold,
// again fails with its error, and b does not run again: a schema change,
// such as a drop of a table that b wrote, is not a conflict. Otherwise again
// counts the conflict.
func (l *Leader) again(view kv.Reader, b batchRun) error {
	for _, p := range b.conflicted {
		if err := p.Check(view); err != nil {
			return err
		}
	}
	l.metrics.TxConflicted(kindBatch)
	if b.limited {
		l.metrics.TxHistoryLimitConflicted(kindBatch)
	}
	return nil
}

// failLong fails the batch b with TX_CONFLICT. b conflicted in each of its
// runs, and its last run took limit or longer. When a precondition of that
// run does not hold on the last committed state, failLong fails with the
// error of the precondition instead, as a run after the conflict would.
func (l *Leader) failLong(ctx context.Context, b *batchRun, limit time.Duration) error {
	view, snap, err := l.snapshot(ctx, b.seen)
	if err != nil {
		return err
	}
	tx := l.newTx(view, snap)
	if err := l.again(view, *b); err != nil {
		return abort(tx, err)
	}
	return abort(tx, dberr.New(reasons.TxConflict, fmt.Sprintf("the batch conflicted with other transactions in each of its %d runs, and its last run took %s, at or over the limit of %s for a batch that the server runs alone", b.runs, b.took, limit)))
}
