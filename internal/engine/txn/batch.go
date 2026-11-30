package txn

import (
	"context"
	"errors"

	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/sql/syntax"
	"github.com/osmiadb/osmia/internal/types"
)

// Step is one statement of a batch: its SQL, and the values of its
// parameters.
type Step struct {
	SQL    string
	Params []types.Value
}

// ExecuteTx runs steps as one batch transaction, and returns the result of
// each step, in the order of steps. It returns after the State Machine
// applied the entry of the batch, so a later transaction reads its writes.
// When a step fails, the batch commits nothing, and ExecuteTx returns the
// error alone.
//
// ExecuteTx parses and checks every step before it takes its snapshot. Then
// it runs the batch at the same time as the other batches. When the batch
// conflicts, it runs the batch again alone, from a new snapshot, and returns
// the results of that run.
func (l *Leader) ExecuteTx(ctx context.Context, steps []Step) ([]exec.Result, error) {
	parsed := make([]*syntax.Parsed, len(steps))
	for i, s := range steps {
		p, err := parse(s.SQL, len(s.Params), exec.EntryTransaction)
		if err != nil {
			return nil, err
		}
		parsed[i] = p
	}
	if err := l.begin(); err != nil {
		return nil, err
	}
	defer l.end()
	results, err := l.runConcurrent(ctx, parsed, steps)
	if errors.Is(err, errConflict) {
		l.metrics.TxConflicted(kindBatch)
		results, err = l.runAlone(ctx, parsed, steps)
	}
	if err != nil {
		return nil, err
	}
	l.metrics.TxCommitted(kindBatch)
	return results, nil
}

// runConcurrent runs the batch of the steps parsed on the last committed
// state, at the same time as the other batches, and commits it. It fails
// with errConflict when the batch conflicts.
func (l *Leader) runConcurrent(ctx context.Context, parsed []*syntax.Parsed, steps []Step) ([]exec.Result, error) {
	view, snap, err := l.snapshot(ctx, l.log.CommittedLSN())
	if err != nil {
		return nil, err
	}
	tx := newTx(view, snap, l.snapshots)
	results, err := run(ctx, tx, parsed, steps)
	if err != nil {
		return nil, abort(tx, err)
	}
	l.hold()
	if err := l.commit(ctx, tx); err != nil {
		return nil, err
	}
	return results, nil
}

// runAlone runs the batch of the steps parsed alone, from its snapshot to
// the append of its entry, and commits it. No other entry comes between its
// snapshot and its entry, so it does not conflict.
func (l *Leader) runAlone(ctx context.Context, parsed []*syntax.Parsed, steps []Step) ([]exec.Result, error) {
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
	tx := newTx(view, snap, l.snapshots)
	results, err := run(ctx, tx, parsed, steps)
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

// run runs the steps parsed in tx, and returns the result of each step. When
// a step fails, run returns its error.
func run(ctx context.Context, tx *Tx, parsed []*syntax.Parsed, steps []Step) ([]exec.Result, error) {
	results := make([]exec.Result, len(steps))
	for i, s := range steps {
		tx.step = i
		res, err := exec.Execute(ctx, tx, parsed[i], s.Params)
		if err == nil {
			err = tx.failed()
		}
		if err != nil {
			return nil, err
		}
		results[i] = res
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
