package exec

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// Run runs the subquery q of the statement for the row row of the query
// level that holds q, whose Env is env: it calls fn with each row of the
// result of q, until fn returns false. The run has its own Env, in which
// row is the first of the outer frames.
//
// A run counts the rows that its nodes hold in the working memory of the
// statement until it ends, and then releases them: a subquery runs once for
// each evaluation of its expression, and the rows of one run are not held
// in the next.
func (r *run) Run(q *bind.Subquery, row []types.Value, env *bind.Env, fn func(row []types.Value) (bool, error)) error {
	sub := &run{tx: r.tx, acct: r.acct.Scope(), subqueries: r.subqueries}
	defer sub.acct.Release()
	inner := *env
	inner.Outer = &bind.Frame{Row: row, Outer: env.Outer}
	inner.Queries = sub
	return sub.rows(r.subqueries[q.Index], &inner, nil, func(row []types.Value, _ int) (bool, error) { return fn(row) })
}
