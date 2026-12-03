package bind

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// autoIncrementColumns binds the AUTO_INCREMENT of the columns of the
// statement s, a step of CREATE TABLE. This server does not run it, so a
// column with it fails with UNIMPLEMENTED.
func (b *binder) autoIncrementColumns(_ *catalog.Table, s *syntax.CreateTable, _ string) error {
	for _, c := range s.Columns {
		if c.AutoIncrement {
			return notBuilt("this server does not run AUTO_INCREMENT")
		}
	}
	return nil
}
