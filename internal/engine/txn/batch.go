package txn

import (
	"context"
	"errors"
	"time"

	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/sql/syntax"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/types"
)

// Step is one statement of a batch: its SQL, the values of its parameters,
// and the condition on its count.
type Step struct {
	SQL    string
	Params []types.Value
	Assert Assertion
}

// ExecuteTx runs steps as one batch transaction, and returns the result of
// each step, in the order of steps. It returns after the State Machine
// applied the entry of the batch, so a later transaction reads its writes.
// When a step fails, or its count does not meet its assertion, the batch
// commits nothing, and ExecuteTx returns the error alone, with the index of
// the step in the metadata.
//
// When fit is not nil, ExecuteTx calls it with the results after the last
// step and before the commit. When fit fails, the batch commits nothing, and
// ExecuteTx returns the error of fit.
//
// ExecuteTx parses and checks every step before it takes its snapshot. Then
// it runs the batch at the same time as the other batches. When the batch
// conflicts, it runs the batch again from a new snapshot, and returns the
// results of the run that commits. A short batch that conflicts in each of
// its runs at the same time as the others then runs alone, so it commits;
// a long one fails with TX_CONFLICT. A precondition of a run that conflicted
// that does not hold on the next snapshot fails the batch with its error,
// and the batch does not run again: a schema change, such as a drop of a
// table that the batch wrote, is not a conflict.
func (l *Leader) ExecuteTx(ctx context.Context, steps []Step, fit func([]exec.Result) error) ([]exec.Result, error) {
	parsed := make([]*syntax.Parsed, len(steps))
	for i, s := range steps {
		p, err := parse(s.SQL, len(s.Params), exec.EntryTransaction)
		if err != nil {
			return nil, AtStep(i, err)
		}
		parsed[i] = p
	}
	if err := l.begin(kindBatch); err != nil {
		return nil, err
	}
	defer l.end(kindBatch)
	results, err := l.runBatch(ctx, &batchRun{parsed: parsed, steps: steps, fit: fit})
	if err != nil {
		return nil, err
	}
	l.metrics.TxCommitted(kindBatch)
	return results, nil
}

// batchRun is a batch that ExecuteTx runs: its steps, the steps parsed,
// and the check of its results before the commit, or nil.
type batchRun struct {
	parsed []*syntax.Parsed
	steps  []Step
	fit    func([]exec.Result) error
	// conflicted holds the preconditions of the run that conflicted, which
	// the next run checks before it runs the batch again.
	conflicted []precondition
	// limited is true when the run that conflicted did so because the
	// history dropped an entry after its snapshot at its limit.
	limited bool
	// runs is the number of the runs at the same time as the other batches.
	runs int
	// took is the time of the statements of the last of those runs.
	took time.Duration
	// seen is the LSN of the last entry when the last run conflicted. The
	// next run reads the state at seen or after it.
	seen statemachine.LSN
}

// runConcurrent runs the batch b on the last committed state, at the same
// time as the other batches, and commits it. After a run of b that
// conflicted, it reads the state with the entries that the run conflicted
// with, and checks the preconditions of that run first. It fails with
// errConflict when the batch conflicts, and then keeps in b the
// preconditions of the run and the LSN of the last entry.
func (l *Leader) runConcurrent(ctx context.Context, b *batchRun) ([]exec.Result, error) {
	view, snap, err := l.snapshot(ctx, max(l.log.CommittedLSN(), b.seen))
	if err != nil {
		return nil, err
	}
	tx := l.newTx(view, snap)
	if b.runs > 0 {
		if err := l.again(view, *b); err != nil {
			return nil, abort(tx, err)
		}
	}
	b.runs++
	start := l.wall.Now()
	results, err := run(ctx, tx, *b)
	b.took = l.wall.Now().Sub(start)
	if err != nil {
		return nil, abort(tx, err)
	}
	l.hold()
	if err := l.commit(ctx, tx); err != nil {
		if c, ok := errors.AsType[conflictError](err); ok {
			b.conflicted = tx.preconditions
			b.limited = errors.Is(err, errHistoryLimit)
			b.seen = c.last
		}
		return nil, err
	}
	return results, nil
}

// runAlone runs the batch b alone, from its snapshot to the append of its
// entry, and commits it. No other entry comes between its snapshot and its
// entry, so it does not conflict. When a precondition of the run of b that
// conflicted does not hold on the snapshot, runAlone fails with its error,
// and does not run b. Otherwise it counts the conflict.
func (l *Leader) runAlone(ctx context.Context, b batchRun) ([]exec.Result, error) {
	if err := l.lock(ctx); err != nil {
		return nil, err
	}
	locked := true
	defer func() {
		if locked {
			l.unlock()
		}
	}()
	view, snap, err := l.snapshot(ctx, l.appended)
	if err != nil {
		return nil, err
	}
	tx := l.newTx(view, snap)
	if err := l.again(view, b); err != nil {
		return nil, abort(tx, err)
	}
	results, err := run(ctx, tx, b)
	if err != nil {
		return nil, abort(tx, err)
	}
	start := l.wall.Now()
	lsn, err := l.commitAlone(ctx, tx)
	l.unlock()
	locked = false
	if err != nil {
		return nil, err
	}
	if lsn != 0 {
		if err := l.committed(ctx, lsn, start); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// run runs the steps of the batch b in tx, checks the assertion of each
// step, and returns the result of each step. Then it checks the results with
// the fit of b. When a step fails, run returns its error with the index of
// the step.
func run(ctx context.Context, tx *Tx, b batchRun) ([]exec.Result, error) {
	results := make([]exec.Result, len(b.steps))
	for i, s := range b.steps {
		tx.step = i
		res, err := exec.Execute(ctx, tx, b.parsed[i], s.Params)
		if err == nil {
			err = tx.failed()
		}
		if err == nil {
			err = s.Assert.check(res)
		}
		if err != nil {
			return nil, AtStep(i, err)
		}
		results[i] = res
	}
	if b.fit != nil {
		if err := b.fit(results); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// abort closes tx, which failed with err, and returns err.
func abort(tx *Tx, err error) error {
	if cerr := tx.close(); cerr != nil {
		return errors.Join(err, cerr)
	}
	return err
}

// parse parses the statement sql, and checks that the RPC e can send it with
// params values of parameters.
func parse(sql string, params int, e exec.Entry) (*syntax.Parsed, error) {
	p, perr := syntax.Parse(sql)
	if perr != nil {
		return nil, perr.DBError()
	}
	if err := exec.Check(p, params, e); err != nil {
		return nil, err
	}
	return p, nil
}
