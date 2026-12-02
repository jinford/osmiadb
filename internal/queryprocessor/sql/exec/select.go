package exec

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// collected is the Rows that keeps the columns and every row.
type collected struct {
	columns []Column
	rows    [][]types.Value
}

func (c *collected) Columns(cols []Column) error {
	c.columns = cols
	return nil
}

func (c *collected) Row(values []types.Value) error {
	c.rows = append(c.rows, values)
	return nil
}

// selectRows runs the plan p of a SELECT. It passes the columns to out,
// and then each row of the result as it makes the row, and returns the
// number of the rows.
//
// It reads the range of the scan of p through Scan. When the scan gives the
// rows in the order of ORDER BY, each row goes to out before the scan reads
// the next. Otherwise the statement holds the rows for which WHERE holds,
// sorts them, and then passes them to out. It counts each row that it holds
// in the working memory of the statement. When r collects the result, each
// row of the result is a row that the statement holds too: a row that the
// statement holds to sort counts once, and a row that the scan gives in the
// order counts when it goes to out. A row of a SELECT without FROM has no
// key and no value, and counts no byte.
func (r *run) selectRows(p *plan.Select, out Rows) (uint64, error) {
	if p.Scan != nil {
		r.tx.UseTable(p.Scan.Table.Def.ID)
	}
	limit, err := r.count(p.Limit, "LIMIT")
	if err != nil {
		return 0, err
	}
	offset, err := r.count(p.Offset, "OFFSET")
	if err != nil {
		return 0, err
	}
	if err := out.Columns(p.Columns); err != nil {
		return 0, err
	}
	var n uint64
	w := &rowWindow{limit: limit, offset: offset, pass: func(row []types.Value, size int) error {
		if r.collect {
			if err := r.acct.Hold(size); err != nil {
				return err
			}
		}
		values := make([]types.Value, len(p.Items))
		for j, x := range p.Items {
			v, err := x.Eval(row, r.params)
			if err != nil {
				return err
			}
			values[j] = v
		}
		n++
		return out.Row(values)
	}}
	if p.Scan == nil {
		ok, err := r.holds(p.Where, nil)
		if err == nil && ok {
			_, err = w.add(nil, 0)
		}
		return n, err
	}
	err = r.readRows(p, w)
	return n, err
}

// readRows reads the rows of the scan of p for which its WHERE holds, in
// the order of its ORDER BY, and adds them to the window w.
func (r *run) readRows(p *plan.Select, w *rowWindow) error {
	order := p.Order
	if p.InOrder {
		// The scan gives the rows in the order. It stops after the rows that
		// the statement returns.
		return r.scan(p.Scan, p.Where, func(row access.Row, size int) (bool, error) {
			return w.add(row.Values, size)
		})
	}
	var all []held
	err := r.scan(p.Scan, p.Where, func(rd access.Row, size int) (bool, error) {
		row := rd.Values
		if err := r.acct.Hold(size); err != nil {
			return false, err
		}
		keys := make([]types.Value, len(order))
		for i, k := range order {
			v, err := k.Value.Eval(row, r.params)
			if err != nil {
				return false, err
			}
			keys[i] = v
		}
		all = append(all, held{row: row, keys: keys})
		return true, nil
	})
	if err != nil {
		return err
	}
	err = r.sortStable(all, func(a, b held) int {
		for i, k := range order {
			if c := compareSorted(a.keys[i], b.keys[i], k.Desc); c != 0 {
				return c
			}
		}
		return 0
	})
	if err != nil {
		return err
	}
	for _, h := range all {
		more, err := w.add(h.row, 0)
		if err != nil || !more {
			return err
		}
		if err := r.acct.Pass(0); err != nil {
			return err
		}
	}
	return nil
}

// held is a row that a statement holds to sort it: the row, and the value of
// each item of ORDER BY for the row.
type held struct {
	row  []types.Value
	keys []types.Value
}

// sortStable sorts rows by cmp, and keeps the order of the rows that cmp
// finds equal. It is a merge sort, which passes each comparison through the
// account of the statement, and stops at the first failure of the account.
// It uses a second slice of the length of rows.
func (r *run) sortStable(rows []held, cmp func(a, b held) int) error {
	src, dst := rows, make([]held, len(rows))
	for width := 1; width < len(rows); width *= 2 {
		for lo := 0; lo < len(rows); lo += 2 * width {
			mid, hi := min(lo+width, len(rows)), min(lo+2*width, len(rows))
			i, j, k := lo, mid, lo
			for ; i < mid && j < hi; k++ {
				if err := r.acct.Pass(0); err != nil {
					return err
				}
				if cmp(src[j], src[i]) < 0 {
					dst[k] = src[j]
					j++
				} else {
					dst[k] = src[i]
					i++
				}
			}
			k += copy(dst[k:], src[i:mid])
			copy(dst[k:], src[j:hi])
		}
		src, dst = dst, src
	}
	copy(rows, src)
	return nil
}

// compareSorted compares a and b for ORDER BY. NULL is after every value in
// ascending order, and before every value in descending order.
func compareSorted(a, b types.Value, desc bool) int {
	var c int
	switch {
	case a.IsNull() && b.IsNull():
		return 0
	case a.IsNull():
		c = 1
	case b.IsNull():
		c = -1
	default:
		c = bind.Compare(a, b)
	}
	if desc {
		return -c
	}
	return c
}

// count returns the value of the expression x of LIMIT or OFFSET, which
// clause names. It is -1 when x is nil. The value is an INT64 that is not
// negative.
func (r *run) count(x *bind.Expr, clause string) (int64, error) {
	if x == nil {
		return -1, nil
	}
	v, err := x.Eval(nil, r.params)
	if err != nil {
		return 0, err
	}
	if v.IsNull() || v.AsInt64() < 0 {
		//msgcheck:allow clause is a keyword of the callers
		return 0, dberr.New(reasons.InvalidValue, fmt.Sprintf("%s takes an INT64 that is not negative and not NULL", clause))
	}
	return v.AsInt64(), nil
}

// rowWindow passes to pass the rows after the first offset rows, and at most
// limit of them, in the order of the calls of add. limit and offset are -1
// when the statement does not have them. pass gets each row with its size
// that the working memory of the statement does not count yet.
type rowWindow struct {
	limit, offset int64
	pass          func(row []types.Value, size int) error
}

// full reports whether the window takes no more row.
func (w *rowWindow) full() bool { return w.limit == 0 }

// add passes row, with size, to pass when row is in the window. It reports
// whether a later row can still be in the window.
func (w *rowWindow) add(row []types.Value, size int) (bool, error) {
	switch {
	case w.full():
		return false, nil
	case w.offset > 0:
		w.offset--
		return true, nil
	}
	if err := w.pass(row, size); err != nil {
		return false, err
	}
	if w.limit > 0 {
		w.limit--
	}
	return !w.full(), nil
}
