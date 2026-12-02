package exec

import (
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// statementMemoryMaxBytes is the limit of the working memory of one
// statement. The working memory is counted in the bytes of the rows that the
// statement holds to sort them: for each row, the bytes of its key and of
// its value as the table stores them. A statement that holds more fails with
// SIZE_LIMIT_EXCEEDED.
const statementMemoryMaxBytes = 64 << 20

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
// sorts them, and then passes them to out.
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
	w := &rowWindow{limit: limit, offset: offset, pass: func(row []types.Value) error {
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
			_, err = w.add(nil)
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
		return r.scan(p.Scan, p.Where, func(row access.Row, _ int) (bool, error) {
			return w.add(row.Values)
		})
	}
	type held struct {
		row  []types.Value
		keys []types.Value
	}
	var all []held
	memory := 0
	err := r.scan(p.Scan, p.Where, func(rd access.Row, size int) (bool, error) {
		row := rd.Values
		memory += size
		if memory > statementMemoryMaxBytes {
			return false, dberr.New(reasons.SizeLimitExceeded, fmt.Sprintf("ORDER BY holds more than the limit of %d bytes of rows to sort them", statementMemoryMaxBytes),
				dberr.Field(reasons.MetadataLimit, "statement_memory"))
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
	slices.SortStableFunc(all, func(a, b held) int {
		for i, k := range order {
			if c := compareSorted(a.keys[i], b.keys[i], k.Desc); c != 0 {
				return c
			}
		}
		return 0
	})
	for _, h := range all {
		more, err := w.add(h.row)
		if err != nil || !more {
			return err
		}
	}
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
// when the statement does not have them.
type rowWindow struct {
	limit, offset int64
	pass          func(row []types.Value) error
}

// full reports whether the window takes no more row.
func (w *rowWindow) full() bool { return w.limit == 0 }

// add passes row to pass when row is in the window. It reports whether a
// later row can still be in the window.
func (w *rowWindow) add(row []types.Value) (bool, error) {
	switch {
	case w.full():
		return false, nil
	case w.offset > 0:
		w.offset--
		return true, nil
	}
	if err := w.pass(row); err != nil {
		return false, err
	}
	if w.limit > 0 {
		w.limit--
	}
	return !w.full(), nil
}
