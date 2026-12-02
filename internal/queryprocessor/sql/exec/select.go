package exec

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// runSelect runs a SELECT, and returns its rows. The count is the number of
// the rows that the statement returns.
func runSelect(r *run, q *syntax.Query) (Result, error) {
	res := collected{rows: [][]types.Value{}}
	n, err := r.selectRows(q, &res)
	if err != nil {
		return Result{}, err
	}
	return Result{Count: n, HasCount: true, Columns: res.columns, Rows: res.rows}, nil
}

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

// selectRows runs SELECT <items> [FROM <table> [AS <alias>]] [WHERE
// <condition>] [ORDER BY <expression> [ASC | DESC], ...] [LIMIT <n>]
// [OFFSET <n>]. It passes the columns to out, and then each row of the
// result as it makes the row, and returns the number of the rows.
//
// It reads the range of the primary key that WHERE gives through Scan.
// ORDER BY that follows the columns of the primary key from the first, each
// in ascending order, takes the rows in the order of the scan, so each row
// goes to out before the scan reads the next. Another ORDER BY holds the
// rows for which WHERE holds, sorts them, and then passes them to out. It
// counts each row that it holds in the working memory of the statement.
func (r *run) selectRows(q *syntax.Query, out Rows) (uint64, error) {
	switch {
	case len(q.With) > 0:
		return 0, notBuilt("this server does not run WITH")
	case len(q.Selects) != 1:
		return 0, notBuilt("this server does not run UNION")
	}
	s := q.Selects[0]
	switch {
	case s.Distinct:
		return 0, notBuilt("this server does not run DISTINCT")
	case len(s.GroupBy) > 0 || s.Having != nil:
		return 0, notBuilt("this server does not run GROUP BY and HAVING")
	case s.From != nil && len(s.From.Joins) > 0:
		return 0, notBuilt("this server does not run JOIN")
	}
	if q.Offset != nil && len(q.OrderBy) == 0 {
		return 0, dberr.New(reasons.InvalidRequest, "OFFSET needs ORDER BY: without an order, the rows that OFFSET skips are not defined")
	}
	sc := &scope{}
	if s.From != nil {
		from, ok := s.From.First.(*syntax.TableName)
		if !ok {
			return 0, notBuilt("this server does not run the functions in FROM")
		}
		t, err := r.useTable(from.Name)
		if err != nil {
			return 0, err
		}
		sc = tableScope(t, from.Name, from.Alias)
	}
	cols, items, err := r.selectItems(s.Items, sc)
	if err != nil {
		return 0, err
	}
	var where *expr
	if s.Where != nil {
		if where, err = r.condition(s.Where, sc); err != nil {
			return 0, err
		}
	}
	order, err := r.orderBy(q.OrderBy, s.Items, items, sc)
	if err != nil {
		return 0, err
	}
	limit, err := r.count(q.Limit, "LIMIT")
	if err != nil {
		return 0, err
	}
	offset, err := r.count(q.Offset, "OFFSET")
	if err != nil {
		return 0, err
	}
	if err := out.Columns(cols); err != nil {
		return 0, err
	}
	var n uint64
	w := &rowWindow{limit: limit, offset: offset, pass: func(row []types.Value) error {
		values := make([]types.Value, len(items))
		for j, x := range items {
			v, err := x.eval(row)
			if err != nil {
				return err
			}
			values[j] = v
		}
		n++
		return out.Row(values)
	}}
	if sc.table == nil {
		ok, err := holds(where, nil)
		if err == nil && ok {
			_, err = w.add(nil)
		}
		return n, err
	}
	err = r.readRows(where, s.Where, sc, order, w)
	return n, err
}

// selectItems checks the items of a SELECT in the scope sc, and returns the
// columns of the result and the expression of each column.
func (r *run) selectItems(list []*syntax.SelectItem, sc *scope) ([]Column, []*expr, error) {
	var cols []Column
	var items []*expr
	for _, item := range list {
		if item.Star {
			if sc.table == nil {
				return nil, nil, dberr.New(reasons.InvalidRequest, "a SELECT with no FROM has no columns for '*'")
			}
			if item.Table != nil {
				if err := sc.qualifies(objectParts(item.Table)); err != nil {
					return nil, nil, err
				}
			}
			for pos, c := range sc.table.Columns {
				cols = append(cols, Column{Name: c.Name, Type: c.Type})
				items = append(items, &expr{
					typ:    columnExprType(c.Type),
					eval:   func(row []types.Value) (types.Value, error) { return row[pos], nil },
					column: pos,
				})
			}
			continue
		}
		x, err := r.compile(item.Expr, sc)
		if err != nil {
			return nil, nil, err
		}
		if x.typ.isNull() {
			return nil, nil, notBuilt("this server does not return a column whose only value is NULL, because the column has no type")
		}
		var name string
		switch {
		case item.Alias != nil:
			name = item.Alias.Name
		case x.column >= 0:
			name = sc.table.Columns[x.column].Name
		}
		cols = append(cols, Column{Name: name, Type: types.Type{Kind: x.typ.kind, Nullable: x.typ.nullable}})
		items = append(items, x)
	}
	return cols, items, nil
}

// objectParts returns the names of n, with the namespace first.
func objectParts(n *syntax.ObjectName) []*syntax.Ident {
	if n.Schema != nil {
		return []*syntax.Ident{n.Schema, n.Name}
	}
	return []*syntax.Ident{n.Name}
}

// sortKey is one item of ORDER BY after the check.
type sortKey struct {
	value *expr
	desc  bool
}

// orderBy checks the items of ORDER BY. An item that is a name alone, and
// the name of an item of the SELECT with AS, sorts by that item. Another
// item is an expression in the scope sc.
func (r *run) orderBy(order []*syntax.OrderItem, list []*syntax.SelectItem, items []*expr, sc *scope) ([]sortKey, error) {
	keys := make([]sortKey, len(order))
	for i, o := range order {
		if l, ok := o.Expr.(*syntax.Literal); ok && l.Kind == syntax.LiteralInt {
			return nil, notBuilt("this server does not sort by the position of an item of the SELECT")
		}
		var x *expr
		if ref, ok := o.Expr.(*syntax.ColumnRef); ok && len(ref.Parts) == 1 {
			pos := 0
			for _, item := range list {
				if item.Star {
					pos += len(sc.table.Columns)
					continue
				}
				if item.Alias != nil && item.Alias.Name == ref.Parts[0].Name {
					x = items[pos]
					break
				}
				pos++
			}
		}
		if x == nil {
			var err error
			if x, err = r.compile(o.Expr, sc); err != nil {
				return nil, err
			}
		}
		keys[i] = sortKey{value: x, desc: o.Desc}
	}
	return keys, nil
}

// inKeyOrder reports whether the rows of the table of sc in the order of the
// primary key are in the order order: each item reads a column of the
// primary key, in the order of the key from the first column, ascending.
func inKeyOrder(order []sortKey, sc *scope) bool {
	pk := sc.table.PrimaryKey.Columns
	if len(order) > len(pk) {
		return false
	}
	for i, k := range order {
		pos, _ := sc.table.ColumnIndex(pk[i])
		if k.desc || k.value.column != pos {
			return false
		}
	}
	return true
}

// readRows reads the rows of the table of sc for which where holds, in the
// order order, and adds them to the window w. cond is the WHERE of the
// statement, or nil.
func (r *run) readRows(where *expr, cond syntax.Expr, sc *scope, order []sortKey, w *rowWindow) error {
	kr, err := r.chooseRange(cond, sc)
	if err != nil {
		return err
	}
	if inKeyOrder(order, sc) {
		// The scan gives the rows in the order. It stops after the rows that
		// the statement returns.
		return r.scan(kr, where, func(row access.Row, _ int) (bool, error) {
			return w.add(row.Values)
		})
	}
	var all []held
	err = r.scan(kr, where, func(rd access.Row, size int) (bool, error) {
		row := rd.Values
		if err := r.acct.Hold(size); err != nil {
			return false, err
		}
		keys := make([]types.Value, len(order))
		for i, k := range order {
			v, err := k.value.eval(row)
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
			if c := compareSorted(a.keys[i], b.keys[i], k.desc); c != 0 {
				return c
			}
		}
		return 0
	})
	if err != nil {
		return err
	}
	for _, h := range all {
		more, err := w.add(h.row)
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
		c = compare(a, b)
	}
	if desc {
		return -c
	}
	return c
}

// count returns the value of the expression e of LIMIT or OFFSET, which
// clause names. It is -1 when e is nil. The value is an INT64 that is not
// negative.
func (r *run) count(e syntax.Expr, clause string) (int64, error) {
	if e == nil {
		return -1, nil
	}
	x, err := r.compile(e, &scope{})
	if err != nil {
		return 0, err
	}
	if !x.typ.isNull() && x.typ.kind != types.Int64 {
		return 0, mismatch(e.Pos(), fmt.Sprintf("%s takes INT64, and the expression has the type %s", clause, x.typ))
	}
	v, err := x.eval(nil)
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
