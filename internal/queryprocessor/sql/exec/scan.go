package exec

import (
	"errors"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// values returns the range of the primary key that pr gives in the
// environment env. It evaluates the values of the key in its order, and
// then the lower and the upper ends. ok is false when no row can be in the
// range, because a value is NULL. The values after a NULL are not
// evaluated.
//
// A value of the range only skips rows for which WHERE does not hold: the
// scan evaluates WHERE on each row in the range. A value whose evaluation
// fails narrows nothing. The range ends before the column of a value of the
// key that fails, and has no bound for an end that fails. The scan then
// reads the rows that the value would skip, and WHERE evaluates the term of
// the value in the order of its terms. So the error of a term that WHERE
// does not reach, after a term that is FALSE, fails no statement, as for a
// term that reads a column. The planner takes no Volatile expression for a
// value of a range, so its evaluation here leaves no trace.
func values(pr plan.Range, env *bind.Env) (r access.Range, ok bool) {
	for _, e := range pr.Equal {
		v, err := e.Eval(nil, env)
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
			v, err := b.Value.Eval(nil, env)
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
// row for which where holds, and its size. fn returns false to stop the
// scan. The scan passes each row through the account of the statement, also
// when where does not hold. It does not read a range that holds no row.
func (r *run) scan(s *plan.Scan, where *bind.Expr, fn func(row access.Row, size int) (bool, error)) error {
	rng, ok := values(s.Range, &r.env)
	if !ok {
		return nil
	}
	err := access.Scan(r.tx, s.Table.Table, rng, func(row access.Row, size int) error {
		ok, err := r.holds(where, row.Values)
		if err != nil {
			return err
		}
		if ok {
			more, err := fn(row, size)
			if err != nil {
				return err
			}
			if !more {
				return errStop
			}
		}
		return r.acct.Pass(size)
	})
	if errors.Is(err, errStop) {
		return nil
	}
	return err
}

// holds reports whether the condition where is TRUE for the row row. FALSE
// and UNKNOWN do not hold. A nil where holds for every row.
func (r *run) holds(where *bind.Expr, row []types.Value) (bool, error) {
	if where == nil {
		return true, nil
	}
	v, err := where.Eval(row, &r.env)
	if err != nil || v.IsNull() {
		return false, err
	}
	return v.AsBool(), nil
}
