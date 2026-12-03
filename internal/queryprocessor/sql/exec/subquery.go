package exec

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// Run runs the subquery q of the statement for the row row of the query
// level that holds q, whose Env is env: it calls fn with each row of the
// result of q and its size, until fn returns false. The run has its own Env,
// in which row is the first of the outer frames.
//
// A run counts the rows that its nodes hold in the working memory of the
// statement until it ends, and then releases them: a subquery runs once for
// each evaluation of its expression, and the rows of one run are not held
// in the next.
func (r *run) Run(q *bind.Subquery, row []types.Value, env *bind.Env, fn func(row []types.Value, size int) (bool, error)) error {
	sub := &run{tx: r.tx, lead: r.lead, acct: r.acct.Scope(), subqueries: r.subqueries, kept: r.kept}
	defer sub.acct.Release()
	inner := *env
	inner.Outer = &bind.Frame{Row: row, Outer: env.Outer}
	inner.Queries = sub
	return sub.rows(r.subqueries[q.Index], &inner, nil, fn)
}

// Keep returns what build gives for the subquery q, and keeps it for the
// statement: the first call for q in the statement calls build, and each
// later call, from any run of the statement, returns what it returned. The
// rows that build holds count in the working memory of the statement in a
// scope of their own, which a build that fails releases, and which the
// statement holds until it ends.
func (r *run) Keep(q *bind.Subquery, build func(hold func(size int) error) (any, error)) (any, error) {
	if v, ok := r.kept[q.Index]; ok {
		return v, nil
	}
	acct := r.acct.Scope()
	v, err := build(acct.Hold)
	if err != nil {
		acct.Release()
		return nil, err
	}
	r.kept[q.Index] = v
	return v, nil
}
