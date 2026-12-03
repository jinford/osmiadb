package bind

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// An expression runs a subquery through its Env: the expression of a
// subquery holds its Subquery, and its evaluation calls Env.Queries.Run with
// the row and the Env of the evaluation. So a subquery runs where the order
// of the evaluation of its expression reaches it, and reads the row of that
// evaluation as the row of the level that encloses it.
//
// A subquery that reads no row outside itself, and is not Volatile, gives
// the same rows at each run in a statement. Its expression computes what it
// needs from the first run, and the statement keeps that through
// Env.Queries.Keep: the answer of EXISTS, the value of a subquery that gives
// one value, and the set of the values of IN. Another subquery runs again at
// each evaluation of its expression, for the row of the evaluation. No
// expression turns a subquery into a join.

// Subquery is a query inside an expression of a statement.
type Subquery struct {
	// Index is the index of the subquery in the subqueries of its
	// statement.
	Index int
	// Query is the query.
	Query *Query
	// Deps is what the query reads outside itself, as the Deps of an
	// expression of the query level that holds the subquery: the columns of
	// that level, and of the levels that enclose it. The expression of the
	// subquery reads them.
	Deps Deps
	// Volatile is true when an expression of the query is Volatile. The
	// expression of the subquery is then Volatile too.
	Volatile bool
}

// Nested holds the subqueries of a statement.
type Nested struct {
	// Subqueries are the subqueries of the statement, at every depth. A
	// subquery comes before the subqueries inside it.
	Subqueries []*Subquery
}

// nest keeps the subqueries qs of the statement.
func (n *Nested) nest(qs []*Subquery) { n.Subqueries = qs }

// subquery binds the query q inside an expression of the scope sc, and adds
// it to the subqueries of the statement. The query reads the columns of sc
// and of the levels that enclose it by their names, after the columns of
// its own FROM.
func (b *binder) subquery(q *syntax.Query, sc *scope) (*Subquery, error) {
	if err := b.rule.subquery(q.At); err != nil {
		return nil, err
	}
	sq := &Subquery{Index: len(b.subqueries)}
	b.subqueries = append(b.subqueries, sq)
	volatile := b.volatile
	inner := newScope(sc)
	bound, err := b.bindQuery(q, inner)
	if err != nil {
		return nil, err
	}
	sq.Query, sq.Deps, sq.Volatile = bound, inner.level.outer, b.volatile > volatile
	return sq, nil
}

// expr returns the expression of the type typ that eval evaluates from the
// subquery q and the operands xs, as newExpr does. It reads the rows that q
// reads outside itself too, and is Volatile when q is. Every expression
// that runs a subquery comes from expr.
func (q *Subquery) expr(typ types.Type, eval evalFunc, xs ...*Expr) *Expr {
	x := newExpr(typ, eval, xs...)
	x.Deps = x.Deps.and(q.Deps)
	x.Volatile = x.Volatile || q.Volatile
	return x
}

// fixed reports whether each run of q in a statement gives the same rows:
// q reads no row outside itself, and is not Volatile.
func (q *Subquery) fixed() bool { return q.Deps.None() && !q.Volatile }

// keep returns what build gives for the subquery q in the environment env.
// For a fixed q, it is what the statement keeps: build runs at the first
// evaluation, and hold counts the rows that its result holds until the
// statement ends. For another q, build runs at each evaluation, and its
// result holds nothing after it, so hold counts nothing.
func keep[R any](q *Subquery, env *Env, build func(hold func(size int) error) (R, error)) (R, error) {
	if !q.fixed() {
		return build(func(int) error { return nil })
	}
	v, err := env.Queries.Keep(q, func(hold func(int) error) (any, error) { return build(hold) })
	if err != nil {
		var none R
		return none, err
	}
	return v.(R), nil
}

// oneColumn returns the column of the subquery q, which what names, and
// which is at the offset at. A query with another number of columns fails
// with TYPE_MISMATCH: its rows are not values of one type.
func oneColumn(q *Subquery, what string, at int) (Column, error) {
	if n := len(q.Query.Columns); n != 1 {
		return Column{}, mismatch(at, fmt.Sprintf("%s has one column, and this subquery has %d", what, n))
	}
	return q.Query.Columns[0], nil
}

// compileExists checks EXISTS (subquery) in the scope sc. EXISTS is TRUE
// when the subquery has a row, and FALSE otherwise: it is never NULL. The
// subquery stops at its first row, and can have any number of columns.
func (b *binder) compileExists(e *syntax.Exists, sc *scope) (*Expr, error) {
	q, err := b.subquery(e.Query, sc)
	if err != nil {
		return nil, err
	}
	return q.expr(types.Of(types.Bool), func(row []types.Value, env *Env) (types.Value, error) {
		found, err := keep(q, env, func(func(int) error) (bool, error) {
			found := false
			err := env.Queries.Run(q, row, env, func([]types.Value, int) (bool, error) {
				found = true
				return false, nil
			})
			return found, err
		})
		if err != nil {
			return types.Value{}, err
		}
		return types.BoolValue(found), nil
	}), nil
}

// compileScalarQuery checks a subquery that gives one value, in the scope
// sc. The query has one column, and its value is the value of that column
// in the row of the query. A query with no row gives the value that has
// nothing: NULL, or the empty Array or Map for a column that has no NULL.
// So the type is the type of the column, Nullable when Nullable can hold
// it, as orNone says. A query with a second row fails with
// VALUE_OUT_OF_RANGE when the expression is evaluated, after that row: one
// value cannot hold the result.
func (b *binder) compileScalarQuery(e *syntax.Subquery, sc *scope) (*Expr, error) {
	q, err := b.subquery(e.Query, sc)
	if err != nil {
		return nil, err
	}
	col, err := oneColumn(q, "a subquery that gives one value", e.Query.At)
	if err != nil {
		return nil, err
	}
	typ := orNone(col.Type)
	none := types.NullOf(typ)
	x := q.expr(typ, func(row []types.Value, env *Env) (types.Value, error) {
		return keep(q, env, func(hold func(int) error) (types.Value, error) {
			v, size, rows := none, 0, 0
			err := env.Queries.Run(q, row, env, func(r []types.Value, n int) (bool, error) {
				if rows++; rows > 1 {
					return false, dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("the subquery at the offset %d returns more than one row, and a subquery that gives one value returns at most one", e.Query.At))
				}
				v, size = r[0], n
				return true, nil
			})
			if err == nil {
				err = hold(size)
			}
			return v, err
		})
	})
	x.keyOf = queryKeys(q.Query)[0]
	return x, nil
}

// compileInQuery checks X [NOT] IN (subquery) in the scope sc. The
// subquery has one column, whose values compare with X as the operands of
// =, and IN follows the rule of IN with a list of those values: TRUE when X
// = a value is TRUE, else UNKNOWN when X = a value is UNKNOWN, and FALSE
// otherwise, also when the subquery has no row. NOT IN is its negation. X is
// checked first unless it is a literal, which takes the type of the column.
// The expression evaluates X, and then runs the subquery.
//
// A fixed subquery gives the set of its values, which the statement keeps,
// and IN looks X up in it. Another subquery runs at each evaluation, and
// stops at the first value that X equals.
func (b *binder) compileInQuery(e *syntax.In, sc *scope) (*Expr, error) {
	name := "the operator IN"
	if e.Not {
		name = "the operator NOT IN"
	}
	var x *Expr
	var err error
	if rank(e.X) == ownType {
		if x, err = b.compile(e.X, sc); err != nil {
			return nil, err
		}
	}
	q, err := b.subquery(e.Query, sc)
	if err != nil {
		return nil, err
	}
	col, err := oneColumn(q, "the subquery of "+name, e.Query.At)
	if err != nil {
		return nil, err
	}
	if x == nil {
		if x, err = b.compileAs(e.X, sc, expect{t: col.Type, compare: true}); err != nil {
			return nil, err
		}
	}
	colType := col.Type
	if y, c := pairRefs(x, &Expr{typ: col.Type, keyOf: queryKeys(q.Query)[0]}); y != x || c.typ.Kind() != col.Type.Kind() {
		x, colType = y, c.typ
	}
	if !alike(x.typ, colType) {
		return nil, mismatch(e.Query.At, fmt.Sprintf("%s compares values of the types %s and %s", name, x.typ, col.Type))
	}
	return q.expr(scalar(types.Bool, holdsNull(x.typ) || holdsNull(col.Type)), func(row []types.Value, env *Env) (types.Value, error) {
		a, err := x.eval(row, env)
		if err != nil {
			return types.Value{}, err
		}
		var t types.Truth
		if q.fixed() {
			var set *valueSet
			if set, err = keep(q, env, func(hold func(int) error) (*valueSet, error) { return collectValues(q, row, env, hold) }); err == nil {
				t, err = set.in(a, env)
			}
		} else {
			t, err = inRows(q, a, row, env)
		}
		if err != nil {
			return types.Value{}, err
		}
		if e.Not {
			t = not(t)
		}
		return truthValue(t), nil
	}, x), nil
}

// inRows runs the subquery q for the row row in env, and returns a IN the
// values of its rows, as valueSet.in does. It stops at the first value that
// a equals, and at the first row when a is NULL, as the result is then
// known.
func inRows(q *Subquery, a types.Value, row []types.Value, env *Env) (types.Truth, error) {
	t := types.False
	err := env.Queries.Run(q, row, env, func(r []types.Value, _ int) (bool, error) {
		if err := env.step(a.Len() + r[0].Len()); err != nil {
			return false, err
		}
		switch types.Eq(a, r[0]) {
		case types.True:
			t = types.True
			return false, nil
		case types.Unknown:
			t = types.Unknown
			return !a.IsNull(), nil
		case types.False:
		}
		return true, nil
	})
	return t, err
}

// valueSet is the set of the values of the rows of a subquery. It holds
// each value once, as types.Equal finds them equal: a value = such a value
// has the result of a = the other.
type valueSet struct {
	// null is true when the set has NULL.
	null bool
	// values holds the values that are not NULL, and byHash the positions
	// of the values of each hash.
	values []types.Value
	byHash map[uint64][]int
	// partial holds the values that hold NULL in an element, a field, or a
	// value of a Map: a = such a value is never TRUE, and can be UNKNOWN.
	partial []types.Value
}

// collectValues runs the subquery q for the row row in env, and returns the
// set of the values of its rows. It counts each value that the set holds
// with hold, by the size of its row.
func collectValues(q *Subquery, row []types.Value, env *Env, hold func(int) error) (*valueSet, error) {
	s := &valueSet{byHash: map[uint64][]int{}}
	err := env.Queries.Run(q, row, env, func(r []types.Value, size int) (bool, error) {
		v := r[0]
		var h uint64
		if v.IsNull() {
			if s.null {
				return true, nil
			}
		} else {
			h = hashOf(v)
			if found, err := s.has(v, h, env); err != nil || found {
				return err == nil, err
			}
		}
		if err := hold(size); err != nil {
			return false, err
		}
		s.add(v, h)
		return true, nil
	})
	return s, err
}

// add adds the value v, whose hash is h, to s, which does not have it.
func (s *valueSet) add(v types.Value, h uint64) {
	if v.IsNull() {
		s.null = true
		return
	}
	s.byHash[h] = append(s.byHash[h], len(s.values))
	s.values = append(s.values, v)
	if holdsNullValue(v) {
		s.partial = append(s.partial, v)
	}
}

// has reports whether s has a value that types.Equal finds equal to v,
// whose hash is h. It counts each comparison in the account of env, and
// stops with its error.
func (s *valueSet) has(v types.Value, h uint64, env *Env) (bool, error) {
	for _, i := range s.byHash[h] {
		if err := env.Work.Pass(v.Len()); err != nil {
			return false, err
		}
		if types.Equal(s.values[i], v) {
			return true, nil
		}
	}
	return false, nil
}

// in returns a IN the values of s in the three-valued logic. a = v is TRUE
// only when a and v are equal and hold no NULL, so in looks a up by its
// hash. a = v is UNKNOWN only when a or v is NULL or holds NULL, so in
// compares a only with those values. It counts each comparison in the
// account of env.
func (s *valueSet) in(a types.Value, env *Env) (types.Truth, error) {
	switch {
	case len(s.values) == 0 && !s.null:
		return types.False, nil
	case a.IsNull():
		return types.Unknown, nil
	}
	if err := env.step(a.Len()); err != nil {
		return types.Unknown, err
	}
	maybe := s.values
	if !holdsNullValue(a) {
		found, err := s.has(a, hashOf(a), env)
		switch {
		case err != nil:
			return types.Unknown, err
		case found:
			return types.True, nil
		}
		maybe = s.partial
	}
	if s.null {
		return types.Unknown, nil
	}
	for _, v := range maybe {
		if err := env.Work.Pass(a.Len() + v.Len()); err != nil {
			return types.Unknown, err
		}
		if types.Eq(a, v) == types.Unknown {
			return types.Unknown, nil
		}
	}
	return types.False, nil
}

// holdsNullValue reports whether the value v is NULL, or holds NULL in an
// element, a field, or a value of a Map. v = v is TRUE for every other
// value, as each part of it equals itself, and UNKNOWN for such a value.
func holdsNullValue(v types.Value) bool { return types.Eq(v, v) != types.True }
