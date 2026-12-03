package bind

import "github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"

// The predicates and the conditional expressions: BETWEEN, IN, LIKE, CASE,
// the operator ||, and the conditional functions.

func init() {
	register(
		function{name: "coalesce"},
		function{name: "nullif"},
	)
}

// notBuiltRange is the message of UNIMPLEMENTED for BETWEEN, IN, and LIKE.
const notBuiltRange = "this server does not run BETWEEN, IN, and LIKE"

// compileBetween checks X [NOT] BETWEEN Low AND High. It fails with
// UNIMPLEMENTED: this server does not run it.
func (b *binder) compileBetween(e *syntax.Between, sc *scope) (*Expr, error) {
	return nil, notBuilt(notBuiltRange)
}

// compileIn checks X [NOT] IN (...). It fails with UNIMPLEMENTED: this
// server does not run it.
func (b *binder) compileIn(e *syntax.In, sc *scope) (*Expr, error) {
	return nil, notBuilt(notBuiltRange)
}

// compileLike checks X [NOT] LIKE Pattern [ESCAPE Escape]. It fails with
// UNIMPLEMENTED: this server does not run it.
func (b *binder) compileLike(e *syntax.Like, sc *scope) (*Expr, error) {
	return nil, notBuilt(notBuiltRange)
}

// compileCase checks CASE. It fails with UNIMPLEMENTED: this server does not
// run it.
func (b *binder) compileCase(e *syntax.Case, sc *scope) (*Expr, error) {
	return nil, notBuilt("this server does not run CASE")
}

// compileConcat checks the chain of the operator ||. It fails with
// UNIMPLEMENTED: this server does not run it.
func (b *binder) compileConcat(e *syntax.Chain, sc *scope) (*Expr, error) {
	return nil, notBuilt("this server does not run the operator ||")
}
