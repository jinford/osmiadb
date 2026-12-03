package plan

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// A statement reads the rows of a table in one range of the keys of the
// primary key. The range comes from the conditions of WHERE, and the choice
// of the conditions depends only on the bound statement. So the range is the
// same in every run of the statement on the same table, and the record of
// the reads of the transaction, which decides its conflicts, holds that
// range.
//
// A condition narrows the range when it is a term of the outermost chain of
// AND of WHERE, or WHERE itself, and it compares a column of the primary key
// with an expression that reads no column and is not Volatile: <column>
// <op> <expression>, or <expression> <op> <column>, or <column> BETWEEN
// <expression> AND <expression>, which is <column> >= the first and <column>
// <= the second. NOT BETWEEN narrows nothing. The executor evaluates
// such an expression once for the statement, before the scan. A Volatile
// expression has a value for each row, so it narrows nothing. The range
// takes the columns of the primary key from the first: each column with a
// condition of '=', and then the next column with conditions of '<', '<=',
// '>', or '>='. The scan still checks WHERE on each row in the range.
//
// A statement that reads the rows of every tenant of a table with a tenant
// column reads the whole table, with no condition: the key of a row has the
// tenant ID before the primary key, so a range of the primary key is a range
// in each tenant, and no range of the keys. Its rows are in the order of the
// tenant ID, and then of the primary key.

// Scan is a read of the rows of a table in a range of its primary key.
type Scan struct {
	Table bind.Table
	Range Range
}

// Range is a range of the primary key: the rows whose first len(Equal)
// columns of the key have the values of Equal, and whose next column is
// after each bound of Lower and before each bound of Upper. Each expression
// reads no column, and is not Volatile.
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
// statement with the condition where reads. where is nil when the statement
// has no WHERE.
func chooseRange(where *bind.Expr, t *bind.Table) Range {
	var r Range
	if where == nil || t.EveryTenant() {
		return r
	}
	terms := []*bind.Expr{where}
	if where.Form == bind.FormAnd {
		terms = where.Args
	}
	// conds holds the conditions on each column of the table, by its
	// position.
	conds := map[int][]condition{}
	for _, x := range terms {
		if x.Form == bind.FormBetween {
			if v, low, high := x.Args[0], x.Args[1], x.Args[2]; v.Column >= 0 && fixed(low) && fixed(high) {
				conds[v.Column] = append(conds[v.Column], condition{op: syntax.OpGe, value: low}, condition{op: syntax.OpLe, value: high})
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
		switch {
		case l.Column >= 0 && fixed(rt):
			conds[l.Column] = append(conds[l.Column], condition{op: x.Op, value: rt})
		case rt.Column >= 0 && fixed(l):
			conds[rt.Column] = append(conds[rt.Column], condition{op: op, value: l})
		}
	}
	for _, id := range t.Def.PrimaryKey.Columns {
		pos, _ := t.Def.ColumnIndex(id)
		var equal *bind.Expr
		for _, c := range conds[pos] {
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

// fixed reports whether x has one value for the whole statement: it reads
// no column, and is not Volatile.
func fixed(x *bind.Expr) bool { return x.Constant && !x.Volatile }

// inKeyOrder reports whether the rows of a scan of the table t are in the
// order order: the scan gives the rows in the order of the primary key, and
// each item reads a column of the primary key, in the order of the key from
// the first column, ascending.
func inKeyOrder(order []bind.SortKey, t *bind.Table) bool {
	pk := t.Def.PrimaryKey.Columns
	if len(order) > len(pk) || (len(order) > 0 && t.EveryTenant()) {
		return false
	}
	for i, k := range order {
		pos, _ := t.Def.ColumnIndex(pk[i])
		if k.Desc || k.Value.Column != pos {
			return false
		}
	}
	return true
}
