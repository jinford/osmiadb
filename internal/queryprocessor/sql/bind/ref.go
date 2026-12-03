package bind

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// A value of REF(T) names a row of the table T by the value of its primary
// key. REF(T) is its own type: it is not the type of the key, and not a REF
// of another table. So a comparison with =, !=, IN, or IS [NOT] DISTINCT
// FROM, and a write to a REF column, take a REF(T) only with one of these:
//
//   - another REF(T), Nullable or not;
//   - the column of the primary key of T, as a statement reads it from a row
//     of T, also through a subquery or a query of WITH that returns the
//     column as it is;
//   - a parameter or a literal of the type of the key, which is a key from
//     outside the DB: the check of the write finds whether its row exists.
//
// Such a value takes the type REF(T) in the comparison or the write, and
// keeps its value: the value of a REF is the value of its key. Every other
// value fails with TYPE_MISMATCH, so that the key of another table, or a
// value that a statement computes, does not pass for a row of T.

// refOf returns the REF type that the type t holds as a whole, without
// Nullable, and true, or false when t is no REF.
func refOf(t types.Type) (types.Type, bool) {
	t = t.NonNull()
	return t, t.Kind() == types.Ref
}

// asRef returns the expression x as a value of the REF type ref when x can
// take its place, as the rules above say, and nil otherwise. NULL alone
// stays NULL alone.
func asRef(ref types.Type, x *Expr) *Expr {
	if isNull(x.typ) {
		return x
	}
	if r, ok := refOf(x.typ); ok {
		if r.Equal(ref) {
			return x
		}
		return nil
	}
	key := ref.KeyType()
	switch {
	case x.keyOf != 0 && x.keyOf == ref.Target().ID:
	case x.outside && key.Kind() != 0 && key.Accepts(x.typ):
	default:
		return nil
	}
	typ := ref
	if x.typ.Nullable() {
		typ, _ = types.NullableOf(ref)
	}
	y := *x
	y.typ, y.keyOf, y.outside = typ, 0, false
	return &y
}

// pairRefs returns the operands a and b of a comparison, with the operand
// that is no REF as a value of the REF of the other, when one is a REF. It
// returns them as they are when neither is a REF, or when the other cannot
// take the place of a REF: the check of the types then refuses the pair.
func pairRefs(a, b *Expr) (*Expr, *Expr) {
	if r, ok := refOf(a.typ); ok {
		if y := asRef(r, b); y != nil {
			return a, y
		}
	} else if r, ok := refOf(b.typ); ok {
		if x := asRef(r, a); x != nil {
			return x, b
		}
	}
	return a, b
}

// groupRefs returns the members xs of a group of values of one type, such
// as the operands of IN, with each member as a value of the REF of the
// first member that is a REF, when one is.
func groupRefs(xs []*Expr) []*Expr {
	var ref types.Type
	found := false
	for _, x := range xs {
		if ref, found = refOf(x.typ); found {
			break
		}
	}
	if !found {
		return xs
	}
	out := make([]*Expr, len(xs))
	for i, x := range xs {
		out[i] = x
		if y := asRef(ref, x); y != nil {
			out[i] = y
		}
	}
	return out
}

// outsideValue reports whether e is a parameter or a literal of one value:
// a key that comes from outside the DB.
func outsideValue(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.Param, *syntax.Literal, *syntax.TypedLiteral:
		return true
	case *syntax.Unary:
		_, ok := negativeNumber(e)
		return ok
	}
	return false
}

// A value that names a row names a row of one tenant, in a table with a
// tenant column: the value of a link, and of the primary key of one column,
// that a statement reads from a row of such a table names a row of the
// tenant of that row. A transaction with a tenant ID reads the rows of one
// tenant, so its keys name its rows. A statement without a tenant ID reads
// the rows of every tenant, and two tenants can have equal keys: the
// expression that reads such a column then gives the value the tenant ID of
// its row, with types.Value.InTenant. The value keeps it through the
// expressions that return it as it is, the subqueries, the queries of WITH,
// and the keys of GROUP BY. So =, IN, IS [NOT] DISTINCT FROM, GROUP BY, and
// DISTINCT compare the tenant of two such values, and a path reads the row
// of the tenant of its value. A parameter and a literal have no tenant ID,
// and equal the key of each tenant.

// inTenant makes the expression x, which reads a column of the relation
// name, give its value the tenant ID of the value of tenantColumn, which
// reads the tenant column of the same row. A NULL gets no tenant ID.
func inTenant(x, tenantColumn *Expr, name string) {
	read := x.eval
	of := "the tenant column of a row of " + name
	x.eval = func(row []types.Value, env *Env) (types.Value, error) {
		v, err := read(row, env)
		if err != nil || v.IsNull() {
			return v, err
		}
		t, err := tenantColumn.eval(row, env)
		if err != nil {
			return types.Value{}, err
		}
		id, err := tenant.Of(t, of)
		if err != nil {
			return types.Value{}, err
		}
		s, _ := id.Get()
		return v.InTenant(s), nil
	}
}

// queryKeys returns, for each column of the result of q, the object ID of
// the table whose primary key of one column the column holds as it is, or
// 0: the column of an item that reads that column alone, in each SELECT
// part of q.
func queryKeys(q *Query) []uint64 {
	keys := make([]uint64, len(q.Columns))
	for j := range keys {
		if j >= len(q.Items) {
			continue
		}
		keys[j] = q.Items[j].keyOf
		for _, p := range q.Parts {
			if j >= len(p.Items) || p.Items[j].keyOf != keys[j] {
				keys[j] = 0
			}
		}
	}
	return keys
}
