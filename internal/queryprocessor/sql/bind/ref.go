package bind

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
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

// keyField returns the step . of the field name on the REF type t: the key
// of the row, when name is the column of the primary key of the target.
// The value of a REF is its key, so the step reads no row. A REF has no
// other field: its value does not hold the other columns of the row.
func (b *binder) keyField(t types.Type, name *syntax.Ident) (foldStep, types.Type, error) {
	r, _ := refOf(t)
	target := r.Target()
	d, found, err := b.catalog.Uses.Descriptor(catalog.ObjectID(target.ID))
	if err != nil {
		return foldStep{}, types.Type{}, err
	}
	def, ok := d.(*catalog.Table)
	if !found || !ok {
		return foldStep{}, types.Type{}, fmt.Errorf("the table %d, which a REF names, has no definition", target.ID)
	}
	if pos, found := def.ColumnIndex(def.PrimaryKey.Columns[0]); found && def.Columns[pos].Name == name.Name {
		typ := r.KeyType()
		if t.Nullable() {
			typ, _ = types.NullableOf(typ)
		}
		return foldStep{apply: func(v, _ types.Value, _ *Env) (types.Value, error) { return v, nil }}, typ, nil
	}
	if _, found := def.ColumnIndexByName(name.Name); !found {
		return foldStep{}, types.Type{}, mismatch(name.At, fmt.Sprintf("the table %s, which the REF names, has no column %s", target.Name, name.Name))
	}
	return foldStep{}, types.Type{}, notBuilt("this server reads only the column of the primary key through a REF, such as r.<column of the key>")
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
