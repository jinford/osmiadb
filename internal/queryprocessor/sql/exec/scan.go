package exec

import (
	"errors"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// values returns the range of the primary key that pr gives with the values
// params of the parameters. It evaluates the values of the key in its
// order, and then the lower and the upper ends. ok is false when no row can
// be in the range, because a value is NULL. The values after a NULL are not
// evaluated.
func values(pr plan.Range, params []types.Value) (r access.Range, ok bool, err error) {
	r.Equal = make([]types.Value, len(pr.Equal))
	for i, e := range pr.Equal {
		if r.Equal[i], err = e.Eval(nil, params); err != nil || r.Equal[i].IsNull() {
			return access.Range{}, false, err
		}
	}
	bounds := func(ends []plan.Bound) ([]access.Bound, bool, error) {
		var out []access.Bound
		for _, b := range ends {
			v, err := b.Value.Eval(nil, params)
			if err != nil || v.IsNull() {
				return nil, false, err
			}
			out = append(out, access.Bound{Value: v, Inclusive: b.Inclusive})
		}
		return out, true, nil
	}
	if r.Lower, ok, err = bounds(pr.Lower); !ok {
		return access.Range{}, false, err
	}
	if r.Upper, ok, err = bounds(pr.Upper); !ok {
		return access.Range{}, false, err
	}
	return r, true, nil
}

// errStop stops a scan before its end.
var errStop = errors.New("stop the scan")

// scan reads the rows of the range of s through Scan, and calls fn with each
// row for which where holds, and its size. fn returns false to stop the
// scan. The scan passes each row through the account of the statement, also
// when where does not hold. It does not read a range that holds no row.
func (r *run) scan(s *plan.Scan, where *bind.Expr, fn func(row access.Row, size int) (bool, error)) error {
	rng, ok, err := values(s.Range, r.params)
	if err != nil || !ok {
		return err
	}
	err = access.Scan(r.tx, s.Table.Table, rng, func(row access.Row, size int) error {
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
	v, err := where.Eval(row, r.params)
	if err != nil || v.IsNull() {
		return false, err
	}
	return v.AsBool(), nil
}
