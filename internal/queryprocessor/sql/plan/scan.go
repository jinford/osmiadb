package plan

import (
	"slices"

	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// A statement reads the rows of a table in ranges of the keys of the
// primary key, each time it reads the table. The ranges come from the
// conditions of WHERE and of the ON that joins the table, and the choice of
// the conditions depends only on the bound statement. So the columns of the
// ranges are the same in every run of the statement on the same table.
//
// A condition narrows the ranges when it is a term of the outermost chain
// of AND of its clause, or the clause itself, and it compares a column of
// the primary key with fixed expressions in one of these forms:
//
//   - <column> = <expression>, and <expression> = <column>;
//   - <column> IN (<expression>, ...);
//   - <column> IS NULL;
//   - <column> <op> <expression>, and <expression> <op> <column>, with '<',
//     '<=', '>', or '>=';
//   - <column> BETWEEN <expression> AND <expression>, which is <column> >=
//     the first and <column> <= the second.
//
// The first three are conditions of equality. NOT BETWEEN, NOT IN, and IS
// NOT NULL narrow nothing. An expression is fixed for a scan when it reads
// no column of the table of the scan and of the items of FROM after it, and
// is not Volatile: it reads the items before the table, the query levels
// that enclose the query, parameters, and literals. The executor evaluates
// such an expression each time it starts the scan, for the row of the items
// before the table. A Volatile expression has a value for each row, so a
// condition with one narrows nothing, also an IN with one in its list.
//
// The ranges take the columns of the primary key from the first: each
// column with a condition of equality, and then the next column with a
// condition of '<', '<=', '>', or '>='. Each condition on such a column
// narrows: the column has a value of each condition of equality, and is in
// the bounds of each other condition. So a row is in the ranges when it
// meets every such condition on the columns of the ranges, and a row that
// fails one of them is in none. The statement still checks its conditions
// on each row in the ranges.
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

// Range is the ranges of the primary key that a scan reads: the rows whose
// first len(Columns) columns of the key meet the conditions of their
// element of Columns. Each element but the last has a condition of
// equality. Each expression is fixed for the scan.
type Range struct {
	Columns []Column
}

// Column holds the conditions on one column of the primary key that narrow
// the ranges of a scan. A value of the column meets them when it is one of
// the values of each element of Equal, after each bound of Lower, and
// before each bound of Upper.
type Column struct {
	// Equal holds the values of each condition of equality on the column:
	// the value of '=', the values of the list of IN, and no value for IS
	// NULL, because no column of a primary key is NULL.
	Equal        [][]*bind.Expr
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
	cols := make([]string, len(s.Range.Columns))
	for i := range cols {
		pos, _ := s.Table.Def.ColumnIndex(s.Table.Def.PrimaryKey.Columns[i])
		cols[i] = s.Table.Def.Columns[pos].Name
	}
	return Read{ObjectType: "TABLE", Schema: s.Table.Schema, Object: s.Table.Object, KeyType: "PRIMARY KEY", RangeColumns: cols, Path: s.Table.As}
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

// chooseRange returns the ranges of the primary key of the table t that a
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
	// fixed reports whether each of xs has one value for a scan of t: it
	// reads no item of FROM from t on, and is not Volatile.
	fixed := func(xs ...*bind.Expr) bool {
		return !slices.ContainsFunc(xs, func(x *bind.Expr) bool { return x.Deps.Items > at.Item || x.Volatile })
	}
	// byColumn holds the conditions on each column of the table, by its
	// position.
	byColumn := map[int]*Column{}
	on := func(pos int) *Column {
		if byColumn[pos] == nil {
			byColumn[pos] = &Column{}
		}
		return byColumn[pos]
	}
	// compare adds the condition that the column at pos compares with
	// value by op, with the column on the left.
	compare := func(pos int, op syntax.BinaryOp, value *bind.Expr) {
		c := on(pos)
		inclusive, lower := lowerOps[op]
		switch {
		case op == syntax.OpEq:
			c.Equal = append(c.Equal, []*bind.Expr{value})
		case lower:
			c.Lower = append(c.Lower, Bound{Value: value, Inclusive: inclusive})
		default:
			c.Upper = append(c.Upper, Bound{Value: value, Inclusive: op == syntax.OpLe})
		}
	}
	for _, x := range conds {
		switch x.Form {
		case bind.FormBetween:
			if pos, ok := position(x.Args[0]); ok && fixed(x.Args[1:]...) {
				compare(pos, syntax.OpGe, x.Args[1])
				compare(pos, syntax.OpLe, x.Args[2])
			}
		case bind.FormIn:
			if pos, ok := position(x.Args[0]); ok && fixed(x.Args[1:]...) {
				c := on(pos)
				c.Equal = append(c.Equal, x.Args[1:])
			}
		case bind.FormIsNull:
			if pos, ok := position(x.Args[0]); ok {
				c := on(pos)
				c.Equal = append(c.Equal, nil)
			}
		case bind.FormCompare:
			op, ok := flipped[x.Op]
			if !ok {
				continue
			}
			l, rt := x.Args[0], x.Args[1]
			if pos, ok := position(l); ok && fixed(rt) {
				compare(pos, x.Op, rt)
			} else if pos, ok := position(rt); ok && fixed(l) {
				compare(pos, op, l)
			}
		case bind.FormOther, bind.FormAnd:
		}
	}
	for _, id := range t.Def.PrimaryKey.Columns {
		pos, _ := t.Def.ColumnIndex(id)
		c := byColumn[pos]
		if c == nil {
			break
		}
		r.Columns = append(r.Columns, *c)
		if len(c.Equal) == 0 {
			break
		}
	}
	return r
}
