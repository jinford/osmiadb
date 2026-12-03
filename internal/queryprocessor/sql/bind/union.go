package bind

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// Union holds the SELECT parts of a query after the first, which UNION
// joins to the result before them.
type Union struct {
	// Parts are the SELECT parts after the first, in their order. Each has
	// as many items as the first part, of the same types.
	Parts []*Query
	// Dedup is the number of the first parts, the first part with them,
	// whose rows the result gives once each: the parts up to the last UNION
	// without ALL. UNION without ALL removes the rows that are equal to a
	// row before them, and a UNION ALL after it adds its rows as they are.
	// Dedup is 0 when every UNION has ALL.
	Dedup int
}

// bindUnion binds the SELECT parts of q after the first, which UNION joins
// to the result before them. sc is the scope of the first SELECT part, and
// sel that part, which becomes what ORDER BY reads. A further part binds in
// a sibling of sc.
//
// The result has the names of the columns of the first part. The parts
// have one number of columns, or the query fails with INVALID_REQUEST. The
// columns at one position have one type, except that a column of a part
// can be Nullable where the column of another part is not: the column of
// the result is then Nullable. Another type fails with TYPE_MISMATCH: no
// value converts to the type of another part. A literal in a part after the
// first is the literal of the type of the column of the first part, as a
// literal is where the clause expects a type.
func (b *binder) bindUnion(q *syntax.Query, sc *scope, sel *selectPart) error {
	if len(q.Selects) == 1 {
		return nil
	}
	first := sel.query
	cols := first.Columns
	nullable := make([]bool, len(cols))
	for j, c := range cols {
		nullable[j] = c.Type.Nullable()
	}
	for i, s := range q.Selects[1:] {
		part, err := b.bindSelectPart(s, sc.sibling())
		if err != nil {
			return err
		}
		p := part.query
		if len(p.Columns) != len(cols) {
			//msgcheck:allow the numbers are counts and an offset
			return dberr.New(reasons.InvalidRequest, fmt.Sprintf("the SELECT after the UNION at the offset %d has %d columns, and the first SELECT has %d; each SELECT of a UNION gives the same number of columns", q.Unions[i].At, len(p.Columns), len(cols)))
		}
		for j := range cols {
			if err := b.unionColumn(s, part, j, cols[j].Type); err != nil {
				return err
			}
			nullable[j] = nullable[j] || p.Columns[j].Type.Nullable()
		}
		first.Parts = append(first.Parts, p)
		if !q.Unions[i].All {
			first.Dedup = i + 2
		}
	}
	for j, c := range cols {
		if nullable[j] {
			cols[j].Type = orNone(c.Type)
		}
	}
	sel.orderByResult()
	return nil
}

// unionColumn checks the column j of the SELECT part part, whose syntax is
// s, against the type t of the column of the first part. A literal of
// another type becomes a literal of t.
func (b *binder) unionColumn(s *syntax.Select, part selectPart, j int, t types.Type) error {
	p := part.query
	got := p.Columns[j].Type
	if got.NonNull().Equal(t.NonNull()) {
		return nil
	}
	// Each item that is no '*' gives one column, so the item of the column
	// is at j while no '*' comes before it.
	var expr syntax.Expr
	for k := 0; k <= j && k < len(s.Items); k++ {
		if s.Items[k].Star {
			break
		}
		if k == j {
			expr = s.Items[k].Expr
		}
	}
	if expr != nil && isLiteral(expr) {
		x, err := b.compileAs(expr, part.sc, expect{t: t.NonNull()})
		if err != nil {
			return err
		}
		if x.typ.NonNull().Equal(t.NonNull()) {
			p.Items[j], p.Columns[j].Type = x, x.typ
			return nil
		}
	}
	at := s.At
	if expr != nil {
		at = expr.Pos()
	}
	return mismatch(at, fmt.Sprintf("UNION joins the column %d of the type %s to a column of the type %s; write CAST to give the columns one type", j+1, got, t))
}

// isLiteral reports whether e is a literal: a constant, a typed literal,
// or a negative number.
func isLiteral(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.Literal, *syntax.TypedLiteral:
		return true
	case *syntax.Unary:
		_, ok := negativeNumber(e)
		return ok
	}
	return false
}
