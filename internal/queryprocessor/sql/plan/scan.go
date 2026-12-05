package plan

import (
	"cmp"
	"slices"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/txn"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// A statement reads the rows of a table by one key of the table, each time
// it reads the table: the primary key, a unique constraint, or an index. It
// reads them in ranges of the key, which come from the conditions of WHERE
// and of the ON that joins the table. The choice of the key and of the
// conditions depends only on the bound statement and the definition of the
// table. So the key and the columns of its ranges are the same in every run
// of the statement on the same definition.
//
// A condition narrows the ranges when it is a term of the outermost chain
// of AND of its clause, or the clause itself, and it compares a column of
// the key with fixed expressions in one of these forms:
//
//   - <column> = <expression>, and <expression> = <column>;
//   - <column> IN (<expression>, ...);
//   - <column> IN (<query>), when the query is Fixed: it reads nothing
//     outside itself, and is not Volatile;
//   - <column> IS NULL;
//   - <column> <op> <expression>, and <expression> <op> <column>, with '<',
//     '<=', '>', or '>=';
//   - <column> BETWEEN <expression> AND <expression>, which is <column> >=
//     the first and <column> <= the second.
//
// The first four are conditions of equality. NOT BETWEEN, NOT IN, and IS
// NOT NULL narrow nothing. The query of IN runs once in the statement, and
// the ranges take each of its values. The Array column of a multi-valued index has an
// entry for each element of the Array, and not for the Array: its
// conditions of equality are has(<column>, <expression>), has_any(<column>,
// <expression>), which is the same as has_any(<expression>, <column>), and
// has_all(<column>, <expression>), and no other condition on it narrows.
// The first of them in the text narrows the ranges: each alone holds the
// rows of all of them. An expression is fixed for a scan when it reads no
// column of the table of the scan and of the items of FROM after it, and is
// not Volatile: it reads the items before the table, the query levels that
// enclose the query, parameters, and literals. The executor evaluates such
// an expression each time it starts the scan, for the row of the items
// before the table. A Volatile expression has a value for each row, so a
// condition with one narrows nothing, also an IN with one in its list.
//
// The ranges of a key take its columns from the first: each column with a
// condition of equality, and then the next column with a condition of '<',
// '<=', '>', or '>='. Each condition on such a column narrows: the column
// has a value of each condition of equality, and is in the bounds of each
// other condition. So a row is in the ranges when it meets every such
// condition on the columns of the ranges, and a row that fails one of them
// is in none. The statement still checks its conditions on each row in the
// ranges. The scan reads by the key whose ranges take the most columns,
// then the most columns with a condition of equality, then the primary key
// before a unique constraint, and a unique constraint before an index, and
// last the key whose name is first in the order of its bytes. A key whose
// ranges take no column narrows nothing, so then the scan reads every row
// by the primary key.
//
// A statement that reads the rows of every tenant of a table with a tenant
// column reads the whole table by its primary key, with no condition: the
// key of a row and of an entry has the tenant ID before the values of its
// columns, so a range of a key is a range in each tenant, and no range of
// the keys. Its rows are in the order of the tenant ID, and then of the
// primary key.

// Scan gives the rows of a table in the ranges of one of its keys. A row of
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

// Range is the key that a scan reads with, and its ranges: the rows whose
// first len(Columns) columns of the key meet the conditions of their
// element of Columns. Each element but the last has a condition of
// equality. Each expression is fixed for the scan.
type Range struct {
	Key     access.Key
	Columns []Column
}

// Column holds the conditions on one column of a key that narrow the ranges
// of a scan. A value of the column meets them when it is one of the values
// of each element of Equal, after each bound of Lower, and before each
// bound of Upper. The Array column of a multi-valued index holds Elements
// alone.
type Column struct {
	// Equal holds the values of each condition of equality on the column:
	// the value of '=', the values of the list of IN, and no value for IS
	// NULL. Queries holds each condition of IN (<query>), of the form
	// bind.FormInQuery: the values of its query are the values of the
	// condition.
	Equal        [][]*bind.Expr
	Queries      []*bind.Expr
	Lower, Upper []Bound
	// Elements is the condition on the elements of the Array column of a
	// multi-valued index, or nil.
	Elements *Elements
}

// Elements is a condition of has, has_any, or has_all on the Array column
// of a multi-valued index: Form is the form of the call, and Value is the
// element of has, or the Array of the elements of has_any and has_all.
type Elements struct {
	Form  bind.Form
	Value *bind.Expr
}

// Bound is one end of a range on a column of a key. Inclusive is true when
// the value itself is in the range.
type Bound struct {
	Value     *bind.Expr
	Inclusive bool
}

// keyDef is a key of a table that a scan can read with: the key, its kind
// and its name as EXPLAIN shows them, and the positions of its columns in
// the table, in the order of the key.
type keyDef struct {
	key     access.Key
	kind    string
	name    string
	columns []keyColumn
}

// keyColumn is a column of a key: its position in the table, whether it
// is the Array column of a multi-valued index, and whether the key holds
// its values in descending order.
type keyColumn struct {
	pos   int
	array bool
	desc  bool
}

// keyDefs returns the keys of the table def in the order in which a scan
// prefers them when their ranges take the same columns: the primary key,
// then the unique constraints, then the indexes, and then the keys of the
// REF columns, each kind in the order of the bytes of the names. The name
// of the key of a REF column is the name of the column.
func keyDefs(def *catalog.Table) []keyDef {
	columns := func(ids ...catalog.ColumnID) []keyColumn {
		out := make([]keyColumn, len(ids))
		for i, id := range ids {
			pos, _ := def.ColumnIndex(id)
			out[i] = keyColumn{pos: pos}
		}
		return out
	}
	keys := []keyDef{{key: access.Key{Kind: access.PrimaryKey}, kind: access.KeyTypePrimaryKey, columns: columns(def.PrimaryKey.Columns...)}}
	var uniques, indexes, refs []keyDef
	for _, u := range def.Uniques {
		uniques = append(uniques, keyDef{key: access.Key{Kind: access.UniqueKey, ID: uint32(u.ID)}, kind: access.KeyTypeUnique, name: u.Name, columns: columns(u.Columns...)})
	}
	for _, ix := range def.Indexes {
		k := keyDef{key: access.Key{Kind: access.IndexKey, ID: uint32(ix.ID)}, kind: access.KeyTypeIndex, name: ix.Name}
		for _, c := range ix.Columns {
			col := columns(c.ID)[0]
			col.array = def.Columns[col.pos].Type.Kind() == types.Array
			col.desc = c.Descending
			k.columns = append(k.columns, col)
		}
		indexes = append(indexes, k)
	}
	for _, r := range def.RefKeys {
		col := columns(r.Column)
		refs = append(refs, keyDef{key: access.Key{Kind: access.RefKey, ID: uint32(r.ID)}, kind: access.KeyTypeRef, name: def.Columns[col[0].pos].Name, columns: col})
	}
	byName := func(a, b keyDef) int { return cmp.Compare(a.name, b.name) }
	slices.SortFunc(uniques, byName)
	slices.SortFunc(indexes, byName)
	slices.SortFunc(refs, byName)
	return slices.Concat(keys, uniques, indexes, refs)
}

// keyOrder returns the columns of the table in whose order the scan s
// gives its rows, from the first, whether each column of the table has
// one value in the ranges of s, and whether the chosen key is a multi-valued
// Array index. The rows of a scan by the primary key are in the order of its
// columns. The rows of a scan by another key are in the order of its entries:
// the columns of the key, and then the non-duplicate columns of the primary
// key (ascending). A multi-valued index has an entry for each element of the
// Array of a row, and the scan passes the row at its first entry, so the
// columns end before the Array column. A scan of the rows of every tenant
// gives its rows in the order of the tenant ID first, so in the order of no
// column.
//
// A column of the ranges has one value when a condition of equality on it
// has one value: '=', IN with one value, or IS NULL.
func (s *Scan) keyOrder() (cols []keyColumn, one []bool, hasArray bool) {
	t := &s.Table
	if t.EveryTenant() {
		return nil, nil, false
	}
	keys := keyDefs(t.Def)
	i := slices.IndexFunc(keys, func(k keyDef) bool { return k.key == s.Range.Key })
	if i < 0 {
		return nil, nil, false
	}
	k := keys[i]
	one = make([]bool, len(t.Def.Columns))
	for j, c := range s.Range.Columns {
		if !k.columns[j].array && slices.ContainsFunc(c.Equal, func(xs []*bind.Expr) bool { return len(xs) <= 1 }) {
			one[k.columns[j].pos] = true
		}
	}
	seen := make([]bool, len(t.Def.Columns))
	for _, c := range k.columns {
		if c.array {
			return cols, one, true
		}
		cols = append(cols, c)
		seen[c.pos] = true
	}
	if k.key.Kind != access.PrimaryKey {
		for _, c := range keys[0].columns {
			if !seen[c.pos] {
				cols = append(cols, c)
			}
		}
	}
	return cols, one, false
}

// read returns the read of s, as EXPLAIN shows it.
func (s *Scan) read() Read { return Read{ObjectType: "TABLE", ReadName: s.ReadName()} }

// ReadName returns the name of the read of s, as EXPLAIN shows it. A scan
// is the source of its reads.
func (s *Scan) ReadName() txn.ReadName {
	n := txn.ReadName{Schema: s.Table.Schema, Object: s.Table.Object, Path: s.Table.As}
	n.KeyType, n.KeyName, n.RangeColumns = access.KeyName(s.Table.Def, s.Range.Key, len(s.Range.Columns))
	return n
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

// chooseRange returns the key and its ranges that a scan of the table t
// with the conditions conds reads. at is the place of t in the FROM of its
// query. A statement that reads one table has it at the zero Place.
func chooseRange(conds []*bind.Expr, t *bind.Table, at Place) Range {
	if len(conds) == 0 || t.EveryTenant() {
		return Range{}
	}
	c := conditionsOf(conds, t, at)
	var best Range
	bestEqual := 0
	for _, k := range keyDefs(t.Def) {
		r, equal := c.rangeOf(k)
		if len(r.Columns) > len(best.Columns) || len(r.Columns) == len(best.Columns) && equal > bestEqual {
			best, bestEqual = r, equal
		}
	}
	return best
}

// conditions holds the conditions that narrow a scan, by the position of
// their column in the table: the conditions of '=', IN, IS NULL, and the
// comparisons in byColumn, and the first condition of has, has_any, or
// has_all in elements.
type conditions struct {
	byColumn map[int]*Column
	elements map[int]*Elements
}

// conditionsOf returns the conditions of conds that narrow a scan of the
// table t at the place at.
func conditionsOf(conds []*bind.Expr, t *bind.Table, at Place) conditions {
	c := conditions{byColumn: map[int]*Column{}, elements: map[int]*Elements{}}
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
	on := func(pos int) *Column {
		if c.byColumn[pos] == nil {
			c.byColumn[pos] = &Column{}
		}
		return c.byColumn[pos]
	}
	// compare adds the condition that the column at pos compares with
	// value by op, with the column on the left.
	compare := func(pos int, op syntax.BinaryOp, value *bind.Expr) {
		col := on(pos)
		inclusive, lower := lowerOps[op]
		switch {
		case op == syntax.OpEq:
			col.Equal = append(col.Equal, []*bind.Expr{value})
		case lower:
			col.Lower = append(col.Lower, Bound{Value: value, Inclusive: inclusive})
		default:
			col.Upper = append(col.Upper, Bound{Value: value, Inclusive: op == syntax.OpLe})
		}
	}
	// elements adds the condition form on the elements of the Array column
	// at pos, unless the column has one.
	elements := func(pos int, form bind.Form, value *bind.Expr) {
		if c.elements[pos] == nil {
			c.elements[pos] = &Elements{Form: form, Value: value}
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
				col := on(pos)
				col.Equal = append(col.Equal, x.Args[1:])
			}
		case bind.FormInQuery:
			if pos, ok := position(x.Args[0]); ok && x.Query.Fixed() {
				col := on(pos)
				col.Queries = append(col.Queries, x)
			}
		case bind.FormIsNull:
			if pos, ok := position(x.Args[0]); ok {
				col := on(pos)
				col.Equal = append(col.Equal, nil)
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
		case bind.FormHas, bind.FormHasAll:
			if pos, ok := position(x.Args[0]); ok && fixed(x.Args[1]) {
				elements(pos, x.Form, x.Args[1])
			}
		case bind.FormHasAny:
			// has_any finds the elements that two Arrays share, so the
			// order of its arguments does not change its value.
			l, rt := x.Args[0], x.Args[1]
			if pos, ok := position(l); ok && fixed(rt) {
				elements(pos, x.Form, rt)
			} else if pos, ok := position(rt); ok && fixed(l) {
				elements(pos, x.Form, l)
			}
		case bind.FormOther, bind.FormAnd:
		}
	}
	return c
}

// rangeOf returns the ranges of the key k that the conditions c give, and
// the number of their columns with a condition of equality.
func (c conditions) rangeOf(k keyDef) (r Range, equal int) {
	r.Key = k.key
	for _, kc := range k.columns {
		if kc.array {
			e := c.elements[kc.pos]
			if e == nil {
				break
			}
			r.Columns = append(r.Columns, Column{Elements: e})
			equal++
			continue
		}
		col := c.byColumn[kc.pos]
		if col == nil {
			break
		}
		r.Columns = append(r.Columns, *col)
		if len(col.Equal) == 0 && len(col.Queries) == 0 {
			break
		}
		equal++
	}
	if len(r.Columns) == 0 {
		return Range{}, 0
	}
	return r, equal
}
