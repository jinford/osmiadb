package bind

import "github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"

// Grouping holds what GROUP BY and HAVING add to a query. This server does
// not run them, so it holds nothing.
type Grouping struct{}

// bindGroup binds GROUP BY and HAVING of s, after FROM and WHERE, and
// before the items of the SELECT. sc is the scope of the query, and out the
// query so far. It returns the scope of the clauses after it: the items of
// the SELECT, and ORDER BY. This server does not run GROUP BY and HAVING.
func (b *binder) bindGroup(s *syntax.Select, sc *scope, _ *Query) (*scope, error) {
	if len(s.GroupBy) > 0 || s.Having != nil {
		return nil, notBuilt("this server does not run GROUP BY and HAVING")
	}
	return sc, nil
}
