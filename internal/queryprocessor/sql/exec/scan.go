package exec

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

func init() { register((*run).scanRows) }

// values returns the ranges of the key that pr gives for the row left of
// the items of FROM before the scan, in the environment env. It evaluates
// the values of the columns of the key in its order. ok is false when no
// row can be in the ranges: a condition of equality has no value but NULL,
// a condition on the elements of an Array has no element, or a bound is
// NULL. The values after it are not evaluated. A NULL of '=' and of IN
// equals no value, so the ranges leave it out, and IS NULL takes the NULL
// of its column.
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
// The values of the list of an IN, and the elements of has_any, grow with
// the statement, and the scan holds them until it ends, so values counts
// them in the account that acct gives, which the scan releases at its end.
// So does the set of the values of the query of an IN (<query>): the
// statement keeps the set for the IN, and the scan holds the ranges of its
// values too. A condition of one value holds one value, as '=' does, and
// counts nothing. The query of an IN runs when the scan starts, and a run
// that fails narrows nothing: the evaluation of the IN in its term then
// runs it again.
func values(pr plan.Range, left []types.Value, env *bind.Env, acct func() *account.Statement, buf *rangeBuffer) (r access.Range, ok bool, err error) {
	r.Key = pr.Key
	buf.columns = buf.columns[:0]
	for _, c := range pr.Columns {
		var col access.Column
		first := len(buf.equal)
		for _, xs := range c.Equal {
			vs, ok, err := equalValues(xs, left, env, acct, buf)
			switch {
			case err != nil:
				return access.Range{}, false, err
			case !ok:
				continue
			case len(vs) == 0:
				return access.Range{}, false, nil
			}
			buf.equal = append(buf.equal, vs)
		}
		for _, x := range c.Queries {
			vs, err := x.Values(env)
			switch {
			case err != nil:
				continue
			case len(vs) == 0:
				return access.Range{}, false, nil
			case len(vs) > 1:
				if err := acct().Hold(access.ValuesSize(vs)); err != nil {
					return access.Range{}, false, err
				}
			}
			buf.equal = append(buf.equal, vs)
		}
		if c.Elements != nil {
			vs, ok, err := elementValues(c.Elements, left, env, acct)
			switch {
			case err != nil:
				return access.Range{}, false, err
			case ok && len(vs) == 0:
				return access.Range{}, false, nil
			case ok:
				buf.equal = append(buf.equal, vs)
			}
		}
		if n := len(buf.equal); n > first {
			col.Equal = buf.equal[first:n:n]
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
		if len(col.Equal)+len(col.Lower)+len(col.Upper) == 0 {
			break
		}
		buf.columns = append(buf.columns, col)
		if len(col.Equal) == 0 {
			break
		}
	}
	if len(buf.columns) > 0 {
		r.Columns = buf.columns
	}
	return r, true, nil
}

// equalValues returns the values of a condition of equality for the row
// left, in the environment env: NULL for IS NULL, which has no expression,
// and the values of the expressions xs of '=' and of IN that are not NULL.
// ok is false when the evaluation of one of them fails: the condition then
// narrows nothing. It counts a list of more than one value in the account
// that acct gives. It appends the values to the values of buf, and returns
// them in a slice of it.
func equalValues(xs []*bind.Expr, left []types.Value, env *bind.Env, acct func() *account.Statement, buf *rangeBuffer) (vs []types.Value, ok bool, err error) {
	first := len(buf.values)
	if xs == nil {
		buf.values = append(buf.values, types.Null())
		return buf.values[first:len(buf.values):len(buf.values)], true, nil
	}
	for _, x := range xs {
		v, err := x.Eval(left, env)
		if err != nil {
			buf.values = buf.values[:first]
			return nil, false, nil
		}
		if !v.IsNull() {
			buf.values = append(buf.values, v)
		}
	}
	vs = buf.values[first:len(buf.values):len(buf.values)]
	if len(xs) > 1 {
		if err := acct().Hold(access.ValuesSize(vs)); err != nil {
			return nil, false, err
		}
	}
	return vs, true, nil
}

// elementValues returns the elements that the condition e on the elements
// of an Array column takes, for the row left, in the environment env: the
// value of has, the elements of has_any, and the first element of has_all,
// which each row of has_all has. A NULL value gives no element, because
// the call is then NULL. ok is false when the condition narrows nothing:
// the evaluation fails, or has_all has no element, for which every row
// holds. It counts the elements of has_any in the account that acct gives.
func elementValues(e *plan.Elements, left []types.Value, env *bind.Env, acct func() *account.Statement) (vs []types.Value, ok bool, err error) {
	v, err := e.Value.Eval(left, env)
	switch {
	case err != nil:
		return nil, false, nil
	case v.IsNull():
		return nil, true, nil
	}
	//exhaustive:ignore
	switch e.Form {
	case bind.FormHas:
		return []types.Value{v}, true, nil
	case bind.FormHasAll:
		if v.Len() == 0 {
			return nil, false, nil
		}
		return v.Elems()[:1], true, nil
	}
	vs = v.Elems()
	if len(vs) > 1 {
		if err := acct().Hold(access.ValuesSize(vs)); err != nil {
			return nil, false, err
		}
	}
	return vs, true, nil
}

// scan reads the rows of the ranges of s through Scan, and calls fn with
// each row and its size. It evaluates the ranges for the row left of the
// items of FROM before s, in the environment env, each time it runs. fn
// returns false to stop the scan. The scan passes each row through the
// account of the statement. It does not read a range that holds no row.
func (r *run) scan(s *plan.Scan, env *bind.Env, left []types.Value, fn func(row access.Row, size int) (bool, error)) error {
	c := r.claim(s)
	defer c.release()
	var scope *account.Statement
	defer func() {
		if scope != nil {
			scope.Release()
		}
	}()
	buf := &rangeBuffer{}
	if c != nil {
		buf = &c.ranges
	}
	rng, ok, err := values(s.Range, left, env, func() *account.Statement {
		if scope == nil {
			scope = r.acct.Scope()
		}
		return scope
	}, buf)
	if err != nil || !ok {
		return err
	}
	tx, err := r.reader(c)
	if err != nil {
		return err
	}
	return access.Scan(tx, r.acct, s.Table.Table, rng, s, func(row access.Row, size int) (bool, error) {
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
