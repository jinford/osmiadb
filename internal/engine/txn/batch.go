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
// it runs the batch alone.
func (l *Leader) ExecuteTx(ctx context.Context, steps []Step, fit func([]exec.Result) error) ([]exec.Result, error) {
	parsed := make([]*syntax.Parsed, len(steps))
	for i, s := range steps {
		p, err := parse(s.SQL, len(s.Params), exec.EntryTransaction)
		if err != nil {
			return nil, AtStep(i, err)
		}
		parsed[i] = p
	}
	if err := l.begin(); err != nil {
		return nil, err
	}
	defer l.end()
	if err := l.lock(ctx); err != nil {
		return nil, err
	}
	defer l.unlock()
	view, snap, err := l.snapshot(ctx, l.appended)
	if err != nil {
		return nil, err
	}
	tx := newTx(view, snap, l.snapshots)
	results := make([]exec.Result, len(steps))
	for i, s := range steps {
		tx.step = i
		res, err := exec.Execute(ctx, tx, parsed[i], s.Params)
		if err == nil {
			err = s.Assert.check(res)
		}
		if err != nil {
			return nil, abort(tx, AtStep(i, err))
		}
		results[i] = res
	}
	if fit != nil {
		if err := fit(results); err != nil {
			return nil, abort(tx, err)
		}
	}
	if err := l.commit(ctx, tx); err != nil {
		return nil, err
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
