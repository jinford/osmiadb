package exec

import (
	"errors"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

func init() { register((*run).scanRows) }

// values returns the range of the primary key that pr gives for the row
// left of the items of FROM before the scan, in the environment env. It
// evaluates the values of the key in its order, and then the lower and the
// upper ends. ok is false when no row can be in the range, because a value
// is NULL. The values after a NULL are not evaluated.
//
// A value of the range only skips rows for which a condition of the
// statement does not hold: the statement evaluates its conditions on each
// row in the range. A value whose evaluation fails narrows nothing. The
// range ends before the column of a value of the key that fails, and has no
// bound for an end that fails. The scan then reads the rows that the value
// would skip, and the condition evaluates the term of the value in the
// order of its terms. So the error of a term that the condition does not
// reach, after a term that is FALSE, fails no statement, as for a term that
// reads a column. The planner takes no Volatile expression for a value of a
// range, so its evaluation here leaves no trace.
func values(pr plan.Range, left []types.Value, env *bind.Env) (r access.Range, ok bool) {
	for _, e := range pr.Equal {
		v, err := e.Eval(left, env)
		switch {
		case err != nil:
			// The ends of the range are on the column after the last value
			// of the key, so they go too.
			return r, true
		case v.IsNull():
			return access.Range{}, false
		}
		r.Equal = append(r.Equal, v)
	}
	bounds := func(ends []plan.Bound) ([]access.Bound, bool) {
		var out []access.Bound
		for _, b := range ends {
			v, err := b.Value.Eval(left, env)
			switch {
			case err != nil:
				continue
			case v.IsNull():
				return nil, false
			}
			out = append(out, access.Bound{Value: v, Inclusive: b.Inclusive})
		}
		return out, true
	}
	if r.Lower, ok = bounds(pr.Lower); !ok {
		return access.Range{}, false
	}
	if r.Upper, ok = bounds(pr.Upper); !ok {
		return access.Range{}, false
	}
	return r, true
}

// errStop stops a scan before its end.
var errStop = errors.New("stop the scan")

// scan reads the rows of the range of s through Scan, and calls fn with each
// row and its size. It evaluates the range for the row left of the items of
// FROM before s, in the environment env, each time it runs. fn returns
// false to stop the scan. The scan passes each row through the account of
// the statement. It does not read a range that holds no row.
func (r *run) scan(s *plan.Scan, env *bind.Env, left []types.Value, fn func(row access.Row, size int) (bool, error)) error {
	rng, ok := values(s.Range, left, env)
	if !ok {
		return nil
	}
	err := access.Scan(r.tx, s.Table.Table, rng, func(row access.Row, size int) error {
		more, err := fn(row, size)
		if err != nil {
			return err
		}
		if !more {
			return errStop
		}
		return r.acct.Pass(size)
	})
	if errors.Is(err, errStop) {
		return nil
	}
	return err
}

// scanRows runs the Scan n: it passes the rows of its range, each with the
// size of its key and of its value as the table stores them.
func (r *run) scanRows(n *plan.Scan, env *bind.Env, left []types.Value, out emit) error {
	return r.scan(n, env, left, func(row access.Row, size int) (bool, error) { return out(row.Values, size) })
}

// scanWhere reads the rows of the range of s, the scan of a statement that
// reads one table, and calls fn with each row for which where holds, and
// its size. fn returns false to stop the scan.
func (r *run) scanWhere(s *plan.Scan, where *bind.Expr, env *bind.Env, fn func(row access.Row, size int) (bool, error)) error {
	return r.scan(s, env, nil, func(row access.Row, size int) (bool, error) {
		ok, err := holds(where, row.Values, env)
		if err != nil || !ok {
			return err == nil, err
		}
		return fn(row, size)
	})
}
