package bind

import "github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"

// Union holds the SELECT parts of a query after the first, which UNION
// joins to the result before them. This server does not run UNION, so it
// holds nothing.
type Union struct{}

// bindUnion binds the SELECT parts of q after the first, which UNION joins
// to the result before them. sc is the scope of the first SELECT part, and
// sel that part, which becomes what ORDER BY reads. A further part binds in
// a sibling of sc. This server does not run UNION.
func (b *binder) bindUnion(q *syntax.Query, _ *scope, _ *selectPart) error {
	if len(q.Selects) != 1 {
		return notBuilt("this server does not run UNION")
	}
	return nil
}
