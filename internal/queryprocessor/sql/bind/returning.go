package bind

import "github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"

// bindReturning binds the items of RETURNING of an INSERT, an UPDATE, or a
// DELETE. items is nil when the statement has no RETURNING. This server
// does not run RETURNING.
func (b *binder) bindReturning(items []*syntax.SelectItem) error {
	if items != nil {
		return notBuilt("this server does not run RETURNING")
	}
	return nil
}

// bindInsertQuery binds the query of INSERT ... SELECT. q is nil for
// INSERT ... VALUES. This server does not run INSERT ... SELECT.
func (b *binder) bindInsertQuery(q *syntax.Query) error {
	if q != nil {
		return notBuilt("this server does not run INSERT ... SELECT")
	}
	return nil
}
