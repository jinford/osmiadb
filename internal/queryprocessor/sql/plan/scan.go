package plan

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// A statement reads the rows of a table in one range of the keys of the
// primary key, each time it reads the table. The range comes from the
// conditions of WHERE and of the ON that joins the table, and the choice of
// the conditions depends only on the bound statement. So the columns of the
// range are the same in every run of the statement on the same table.
//
// A condition narrows the range when it is a term of the outermost chain of
// AND of its clause, or the clause itself, and it compares a column of the
// primary key with a fixed expression: <column> <op> <expression>, or
// <expression> <op> <column>, or <column> BETWEEN <expression> AND
// <expression>, which is <column> >= the first and <column> <= the second.
// NOT BETWEEN narrows nothing. An expression is fixed for a scan when it
// reads no column of the table of the scan and of the items of FROM after
// it, and is not Volatile: it reads the items before the table, the query
// levels that enclose the query, parameters, and literals. The executor
// evaluates such an expression each time it starts the scan, for the row of
// the items before the table. A Volatile expression has a value for each
// row, so it narrows nothing. The range takes the columns of the primary key
// from the first: each column with a condition of '=', and then the next
// column with conditions of '<', '<=', '>', or '>='. The statement still
// checks its conditions on each row in the range.
//
// A statement that reads the rows of every tenant of a table with a tenant
// column reads the whole table, with no condition: the key of a row has the
// tenant ID before the primary key, so a range of the primary key is a range
// in each tenant, and no range of the keys. Its rows are in the order of the
// tenant ID, and then of the primary key.

// Scan gives the rows of a table in a range of its primary key. A row of
// Scan holds the columns of the table, in their order.
type Scan struct {
	Table bind.Table
	// At is the offset of the table in the text of the statement. It is 0
	// for the table of an UPDATE and of a DELETE, which is before every
	// other table of its statement.
	At    int
	Range Range
}

// Inputs returns no node.
func (*Scan) Inputs() []Node { return nil }

// Width returns the number of the columns of the table.
func (s *Scan) Width() int { return len(s.Table.Def.Columns) }

func init() {
	registerSource(func(t *bind.Table, item bind.FromItem, at Place, conds []*bind.Expr) Node {
		return &Scan{Table: *t, At: item.At, Range: chooseRange(conds, t, at)}
	})
}

// Range is a range of the primary key: the rows whose first len(Equal)
// columns of the key have the values of Equal, and whose next column is
// after each bound of Lower and before each bound of Upper. Each expression
// is fixed for the scan.
type Range struct {
	Equal        []*bind.Expr
	Lower, Upper []Bound
}

// Bound is one end of a range on a column of the primary key. Inclusive is
// true when the value itself is in the range.
type Bound struct {
	Value     *bind.Expr
	Inclusive bool
}

// read returns the read of s, as EXPLAIN shows it.
func (s *Scan) read() Read {
	n := len(s.Range.Equal)
	if len(s.Range.Lower) > 0 || len(s.Range.Upper) > 0 {
		n++
	}
	cols := make([]string, n)
	for i := range cols {
		pos, _ := s.Table.Def.ColumnIndex(s.Table.Def.PrimaryKey.Columns[i])
		cols[i] = s.Table.Def.Columns[pos].Name
	}
	return Read{ObjectType: "TABLE", Schema: s.Table.Schema, Object: s.Table.Object, KeyType: "PRIMARY KEY", RangeColumns: cols}
}

// flipped holds the operator that compares b with a, for each operator that
// compares a with b.
var flipped = map[syntax.BinaryOp]syntax.BinaryOp{
	syntax.OpEq: syntax.OpEq,
	syntax.OpLt: syntax.OpGt,
	syntax.OpLe: syntax.OpGe,
	syntax.OpGt: syntax.OpLt,
	syntax.OpGe: syntax.OpLe,
}

// lowerOps holds the operators of the conditions that give the lower end of
// a range, with whether the end is in the range. The other operators of
// flipped, but '=', give the upper end.
var lowerOps = map[syntax.BinaryOp]bool{syntax.OpGt: false, syntax.OpGe: true}

// condition is a condition on one column of the primary key: the column
// compares with value by op, with the column on the left.
type condition struct {
	op    syntax.BinaryOp
	value *bind.Expr
}

// chooseRange returns the range of the primary key of the table t that a
// scan with the conditions conds reads. at is the place of t in the FROM
// of its query. A statement that reads one table has it at the zero Place.
func chooseRange(conds []*bind.Expr, t *bind.Table, at Place) Range {
	var r Range
	if len(conds) == 0 || t.EveryTenant() {
		return r
	}
	// position returns the position in t of the column that x reads, when x
	// is a column of t alone.
	position := func(x *bind.Expr) (int, bool) {
		pos := x.Slot - at.Offset
		return pos, x.Slot >= 0 && pos >= 0 && pos < len(t.Def.Columns)
	}
	// fixed reports whether x has one value for a scan of t: it reads no
	// item of FROM from t on, and is not Volatile.
	fixed := func(x *bind.Expr) bool { return x.Deps.Items <= at.Item && !x.Volatile }
	// byColumn holds the conditions on each column of the table, by its
	// position.
	byColumn := map[int][]condition{}
	for _, x := range conds {
		if x.Form == bind.FormBetween {
			if pos, ok := position(x.Args[0]); ok && fixed(x.Args[1]) && fixed(x.Args[2]) {
				byColumn[pos] = append(byColumn[pos], condition{op: syntax.OpGe, value: x.Args[1]}, condition{op: syntax.OpLe, value: x.Args[2]})
			}
			continue
		}
		if x.Form != bind.FormCompare {
			continue
		}
		op, ok := flipped[x.Op]
		if !ok {
			continue
		}
		l, rt := x.Args[0], x.Args[1]
		if pos, ok := position(l); ok && fixed(rt) {
			byColumn[pos] = append(byColumn[pos], condition{op: x.Op, value: rt})
		} else if pos, ok := position(rt); ok && fixed(l) {
			byColumn[pos] = append(byColumn[pos], condition{op: op, value: l})
		}
	}
	for _, id := range t.Def.PrimaryKey.Columns {
		pos, _ := t.Def.ColumnIndex(id)
		var equal *bind.Expr
		for _, c := range byColumn[pos] {
			inclusive, lower := lowerOps[c.op]
			switch {
			case c.op == syntax.OpEq:
				if equal == nil {
					equal = c.value
				}
			case lower:
				r.Lower = append(r.Lower, Bound{Value: c.value, Inclusive: inclusive})
			default:
				r.Upper = append(r.Upper, Bound{Value: c.value, Inclusive: c.op == syntax.OpLe})
			}
		}
		if equal == nil {
			break
		}
		r.Equal = append(r.Equal, equal)
		r.Lower, r.Upper = nil, nil
	}
	return r
}
