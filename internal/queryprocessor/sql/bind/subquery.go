package bind

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// An expression runs a subquery through its Env: the expression of a
// subquery holds its Subquery, and its evaluation calls Env.Queries.Run with
// the row and the Env of the evaluation. So a subquery runs where the order
// of the evaluation of its expression reaches it, once for each such
// evaluation, and reads the row of that evaluation as the row of the level
// that encloses it.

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

// notBuiltSubquery is the message of UNIMPLEMENTED for a subquery.
const notBuiltSubquery = "this server does not run subqueries"

// compileExists checks EXISTS (subquery) in the scope sc. This server does
// not run subqueries.
func (b *binder) compileExists(*syntax.Exists, *scope) (*Expr, error) {
	return nil, notBuilt(notBuiltSubquery)
}

// compileScalarQuery checks a subquery that gives one value, in the scope
// sc. This server does not run subqueries.
func (b *binder) compileScalarQuery(*syntax.Subquery, *scope) (*Expr, error) {
	return nil, notBuilt(notBuiltSubquery)
}

// compileInQuery checks X [NOT] IN (subquery) in the scope sc. This server
// does not run subqueries.
func (b *binder) compileInQuery(*syntax.In, *scope) (*Expr, error) {
	return nil, notBuilt(notBuiltSubquery)
}
