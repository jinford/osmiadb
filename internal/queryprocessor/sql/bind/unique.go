package bind

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// uniqueConstraints binds the UNIQUE constraints of the statement s, a step
// of CREATE TABLE. This server does not run them, so a statement with one
// fails with UNIMPLEMENTED.
func (b *binder) uniqueConstraints(_ *catalog.Table, s *syntax.CreateTable, _ string) error {
	for _, c := range s.Constraints {
		if c.Kind == syntax.ConstraintUnique {
			return notBuilt("this server does not run UNIQUE constraints")
		}
	}
	return nil
}
