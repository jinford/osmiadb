package txn

import (
	"context"

	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/types"
)

// Query runs the query sql with the values params of its parameters on the
// last committed state, and returns its result. A query runs at the same
// time as the batches, and never conflicts.
func (l *Leader) Query(ctx context.Context, sql string, params []types.Value) (exec.Result, error) {
	p, err := parse(sql, len(params), exec.EntryQuery)
	if err != nil {
		return exec.Result{}, err
	}
	if err := l.begin(); err != nil {
		return exec.Result{}, err
	}
	defer l.end()
	view, snap, err := l.snapshot(ctx, l.log.CommittedLSN())
	if err != nil {
		return exec.Result{}, err
	}
	tx := newTx(view, snap, l.snapshots)
	res, err := exec.Execute(ctx, tx, p, params)
	if cerr := tx.close(); cerr != nil {
		return exec.Result{}, cerr
	}
	if err != nil {
		return exec.Result{}, err
	}
	return res, nil
}
