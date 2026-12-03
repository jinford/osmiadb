package bind

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// columnExpressions binds the DEFAULT and the AS (...) STORED of the
// columns of the statement s, a step of CREATE TABLE. This server runs
// neither, so a column with one fails with UNIMPLEMENTED.
func (b *binder) columnExpressions(_ *catalog.Table, s *syntax.CreateTable, _ string) error {
	for _, c := range s.Columns {
		if c.Default != nil || c.Generated != nil {
			return notBuilt("this server does not run DEFAULT and AS (...) STORED")
		}
	}
	return nil
}
