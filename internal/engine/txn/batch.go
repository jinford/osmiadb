package txn

import (
	"context"
	"errors"

	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/sql/syntax"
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
// conflicts, it runs the batch again alone, from a new snapshot, and returns
// the results of that run. A precondition of the first run that does not
// hold on that snapshot fails the batch with its error, and the batch does
// not run again: a schema change, such as a drop of a table that the batch
// wrote, is not a conflict.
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
	b := batchRun{parsed: parsed, steps: steps, fit: fit}
	results, err := l.runConcurrent(ctx, &b)
	if errors.Is(err, errConflict) {
		results, err = l.runAlone(ctx, b)
	}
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
	// the run alone checks before it runs the batch again.
	conflicted []precondition
	// limited is true when the run conflicted because the history dropped
	// an entry after its snapshot at its limit.
	limited bool
}

// runConcurrent runs the batch b on the last committed state, at the same
// time as the other batches, and commits it. It fails with errConflict when
// the batch conflicts, and then keeps the preconditions of the run in b.
func (l *Leader) runConcurrent(ctx context.Context, b *batchRun) ([]exec.Result, error) {
	view, snap, err := l.snapshot(ctx, l.log.CommittedLSN())
	if err != nil {
		return nil, err
	}
	tx := l.newTx(view, snap)
	results, err := run(ctx, tx, *b)
	if err != nil {
		return nil, abort(tx, err)
	}
	l.hold()
	if err := l.commit(ctx, tx); err != nil {
		if errors.Is(err, errConflict) {
			b.conflicted = tx.preconditions
			b.limited = errors.Is(err, errHistoryLimit)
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
	for _, p := range b.conflicted {
		if err := p.Check(view); err != nil {
			return nil, abort(tx, err)
		}
	}
	l.metrics.TxConflicted(kindBatch)
	if b.limited {
		l.metrics.TxHistoryLimitConflicted(kindBatch)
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
