package exec

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

func init() { register((*run).withScan) }

// withScan runs the WithScan n: it runs the query of WITH again, and passes
// each row of its result with the size that the query gives the row.
//
// The query reads the rows of the levels that enclose the level that has
// the WITH, and not the row of that level. Its run counts the rows that its
// nodes hold in the working memory of the statement until it ends, and
// then releases them, as the run of a subquery does.
func (r *run) withScan(n *plan.WithScan, env *bind.Env, _ []types.Value, out emit) error {
	// The frame of the level that has the WITH: the query binds as a
	// subquery of that level.
	outer := &bind.Frame{Outer: env.Outer}
	if n.Up > 0 {
		outer = env.Outer
		for range n.Up - 1 {
			outer = outer.Outer
		}
	}
	sub := *r
	sub.acct = r.acct.Scope()
	defer sub.acct.Release()
	inner := *env
	inner.Outer = outer
	inner.Queries = &sub
	return sub.rows(r.subqueries[n.Query], &inner, nil, out)
}
