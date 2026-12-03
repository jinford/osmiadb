package exec

import (
	"slices"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

func init() { register((*run).scanRows) }

// values returns the ranges of the primary key that pr gives for the row
// left of the items of FROM before the scan, in the environment env. It
// evaluates the values of the columns of the key in its order. ok is false
// when no row can be in the ranges: a condition of equality has no value
// but NULL, or a bound is NULL. The values after it are not evaluated.
//
// A value of the ranges only skips rows for which a condition of the
// statement does not hold: the statement evaluates its conditions on each
// row in the ranges. A condition with a value whose evaluation fails
// narrows nothing: the scan then reads the rows that the condition would
// skip, and the statement evaluates the term of the condition in the order
// of its terms. So the error of a term that the statement does not reach,
// after a term that is FALSE, fails no statement, as for a term that reads
// a column. A column of the key that keeps no condition of equality ends
// the ranges: its bounds still narrow them, and the columns after it do
// not. The planner takes no Volatile expression for a value of a range, so
// its evaluation here leaves no trace.
//
// The values of the list of an IN grow with the statement, and the scan
// holds them until it ends, so values counts them in the account that acct
// gives, which the scan releases at its end. A condition of one value holds
// one value, as '=' does, and counts nothing.
func values(pr plan.Range, left []types.Value, env *bind.Env, acct func() *account.Statement) (r access.Range, ok bool, err error) {
	for _, c := range pr.Columns {
		var col access.Column
		for _, xs := range c.Equal {
			vs, ok := equalValues(xs, left, env)
			if !ok {
				continue
			}
			if len(vs) > 1 {
				if err := acct().Hold(access.ValuesSize(vs)); err != nil {
					return access.Range{}, false, err
				}
			}
			if !slices.ContainsFunc(vs, func(v types.Value) bool { return !v.IsNull() }) {
				return access.Range{}, false, nil
			}
			col.Equal = append(col.Equal, vs)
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
		if col.Lower, ok = bounds(c.Lower); !ok {
			return access.Range{}, false, nil
		}
		if col.Upper, ok = bounds(c.Upper); !ok {
			return access.Range{}, false, nil
		}
		r.Columns = append(r.Columns, col)
		if len(col.Equal) == 0 {
			break
		}
	}
	return r, true, nil
}

// equalValues returns the values of the expressions xs of a condition of
// equality for the row left, in the environment env. ok is false when the
// evaluation of one of them fails: the condition then narrows nothing.
func equalValues(xs []*bind.Expr, left []types.Value, env *bind.Env) (vs []types.Value, ok bool) {
	vs = make([]types.Value, len(xs))
	for i, x := range xs {
		v, err := x.Eval(left, env)
		if err != nil {
			return nil, false
		}
		vs[i] = v
	}
	return vs, true
}

// scan reads the rows of the ranges of s through Scan, and calls fn with
// each row and its size. It evaluates the ranges for the row left of the
// items of FROM before s, in the environment env, each time it runs. fn
// returns false to stop the scan. The scan passes each row through the
// account of the statement. It does not read a range that holds no row.
func (r *run) scan(s *plan.Scan, env *bind.Env, left []types.Value, fn func(row access.Row, size int) (bool, error)) error {
	var scope *account.Statement
	defer func() {
		if scope != nil {
			scope.Release()
		}
	}()
	rng, ok, err := values(s.Range, left, env, func() *account.Statement {
		if scope == nil {
			scope = r.acct.Scope()
		}
		return scope
	})
	if err != nil || !ok {
		return err
	}
	return access.Scan(r.tx, r.acct, s.Table.Table, rng, func(row access.Row, size int) (bool, error) {
		more, err := fn(row, size)
		if err != nil || !more {
			return false, err
		}
		return true, r.acct.Pass(size)
	})
}

// scanRows runs the Scan n: it passes the rows of its ranges, each with the
// size of its key and of its value as the table stores them.
func (r *run) scanRows(n *plan.Scan, env *bind.Env, left []types.Value, out emit) error {
	return r.scan(n, env, left, func(row access.Row, size int) (bool, error) { return out(row.Values, size) })
}

// scanWhere reads the rows of the ranges of s, the scan of a statement that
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
