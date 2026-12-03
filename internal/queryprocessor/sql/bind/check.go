package bind

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// checkConstraints binds the CHECK constraints of the statement s, a step
// of CREATE TABLE. This server does not run them, so a statement with one
// fails with UNIMPLEMENTED.
func (b *binder) checkConstraints(_ *catalog.Table, s *syntax.CreateTable, _ string) error {
	for _, c := range s.Constraints {
		if c.Kind == syntax.ConstraintCheck {
			return notBuilt("this server does not run CHECK constraints")
		}
	}
	return nil
}
