package exec

import (
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/sql/syntax"
	"github.com/osmiadb/osmia/internal/types"
)

// statementMemoryMaxBytes is the limit of the working memory of one
// statement. The working memory is counted in the bytes of the rows that the
// statement holds to sort them: for each row, the bytes of its key and of
// its value as the table stores them. A statement that holds more fails with
// SIZE_LIMIT_EXCEEDED.
const statementMemoryMaxBytes = 64 << 20

// runSelect runs SELECT <items> [FROM <table> [AS <alias>]] [WHERE
// <condition>] [ORDER BY <expression> [ASC | DESC], ...] [LIMIT <n>]
// [OFFSET <n>]. It reads the range of the primary key that WHERE gives
// through Scan. ORDER BY that follows the columns of the primary key from the
// first, each in ascending order, takes the rows in the order of the scan.
// Another ORDER BY holds the rows for which WHERE holds, and sorts them. The
// count is the number of the rows that the statement returns.
func runSelect(r *run, q *syntax.Query) (Result, error) {
	switch {
	case len(q.With) > 0:
		return Result{}, notBuilt("this server does not run WITH")
	case len(q.Selects) != 1:
		return Result{}, notBuilt("this server does not run UNION")
	}
	s := q.Selects[0]
	switch {
	case s.Distinct:
		return Result{}, notBuilt("this server does not run DISTINCT")
	case len(s.GroupBy) > 0 || s.Having != nil:
		return Result{}, notBuilt("this server does not run GROUP BY and HAVING")
	case s.From != nil && len(s.From.Joins) > 0:
		return Result{}, notBuilt("this server does not run JOIN")
	}
	if q.Offset != nil && len(q.OrderBy) == 0 {
		return Result{}, dberr.New(reasons.InvalidRequest, "OFFSET needs ORDER BY: without an order, the rows that OFFSET skips are not defined")
	}
	sc := &scope{}
	if s.From != nil {
		from, ok := s.From.First.(*syntax.TableName)
		if !ok {
			return Result{}, notBuilt("this server does not run the functions in FROM")
		}
		t, name, err := table(from.Name, r.tx.Lookup)
		if err != nil {
			return Result{}, err
		}
		sc = tableScope(t, name, from.Name, from.Alias)
	}
	cols, items, err := r.selectItems(s.Items, sc)
	if err != nil {
		return Result{}, err
	}
	var where *expr
	if s.Where != nil {
		if where, err = r.condition(s.Where, sc); err != nil {
			return Result{}, err
		}
	}
	order, err := r.orderBy(q.OrderBy, s.Items, items, sc)
	if err != nil {
		return Result{}, err
	}
	limit, err := r.count(q.Limit, "LIMIT")
	if err != nil {
		return Result{}, err
	}
	offset, err := r.count(q.Offset, "OFFSET")
	if err != nil {
		return Result{}, err
	}
	var rows [][]types.Value
	if sc.table == nil {
		ok, err := holds(where, nil)
		if err != nil {
			return Result{}, err
		}
		if ok {
			rows = [][]types.Value{nil}
		}
	} else {
		if rows, err = r.readRows(where, s.Where, sc, order, limit, offset); err != nil {
			return Result{}, err
		}
	}
	rows = window(rows, limit, offset)
	out := make([][]types.Value, len(rows))
	for i, row := range rows {
		out[i] = make([]types.Value, len(items))
		for j, x := range items {
			if out[i][j], err = x.eval(row); err != nil {
				return Result{}, err
			}
		}
	}
	return Result{Count: uint64(len(out)), HasCount: true, Columns: cols, Rows: out}, nil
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
// order order. cond is the WHERE of the statement, or nil. limit and offset
// are -1 when the statement does not have them.
func (r *run) readRows(where *expr, cond syntax.Expr, sc *scope, order []sortKey, limit, offset int64) ([][]types.Value, error) {
	kr, err := r.chooseRange(cond, sc)
	if err != nil {
		return nil, err
	}
	var rows [][]types.Value
	if inKeyOrder(order, sc) {
		// The scan gives the rows in the order. It stops after the rows that
		// the statement returns.
		need := int64(-1)
		if limit >= 0 {
			need = limit + max(offset, 0)
		}
		err := r.scan(kr, where, func(_ []byte, row []types.Value, _ int) (bool, error) {
			if need == 0 {
				return false, nil
			}
			rows = append(rows, row)
			return need < 0 || int64(len(rows)) < need, nil
		})
		return rows, err
	}
	type held struct {
		row  []types.Value
		keys []types.Value
	}
	var all []held
	memory := 0
	err = r.scan(kr, where, func(_ []byte, row []types.Value, size int) (bool, error) {
		memory += size
		if memory > statementMemoryMaxBytes {
			return false, dberr.New(reasons.SizeLimitExceeded, fmt.Sprintf("ORDER BY holds more than the limit of %d bytes of rows to sort them", statementMemoryMaxBytes),
				dberr.Field(reasons.MetadataLimit, "statement_memory"))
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
		return nil, err
	}
	slices.SortStableFunc(all, func(a, b held) int {
		for i, k := range order {
			if c := compareSorted(a.keys[i], b.keys[i], k.desc); c != 0 {
				return c
			}
		}
		return 0
	})
	rows = make([][]types.Value, len(all))
	for i, h := range all {
		rows[i] = h.row
	}
	return rows, nil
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
		//msgcheck:allow clause is a keyword of the callers, and the names of types are constants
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

// window returns the rows of rows after the first offset rows, and at most
// limit of them. limit and offset are -1 when the statement does not have
// them.
func window(rows [][]types.Value, limit, offset int64) [][]types.Value {
	if offset > 0 {
		if offset >= int64(len(rows)) {
			return nil
		}
		rows = rows[offset:]
	}
	if limit >= 0 && limit < int64(len(rows)) {
		rows = rows[:limit]
	}
	return rows
}
