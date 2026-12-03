package bind

import "github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"

// bindWith binds the queries of WITH of q, whose names the FROM of q and of
// the queries inside it can read. This server does not run WITH.
func (b *binder) bindWith(q *syntax.Query, _ *scope) error {
	if len(q.With) > 0 {
		return notBuilt("this server does not run WITH")
	}
	return nil
}

// withQuery binds the item name of FROM when it names a query of WITH: it
// adds the relation of the query to the scope sc, and returns the source of
// its rows. ok is false when name names no query of WITH, and then the item
// is a table.
func (b *binder) withQuery(_ *syntax.TableName, _ *scope) (src Source, ok bool, err error) {
	return nil, false, nil
}
