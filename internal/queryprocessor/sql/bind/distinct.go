package bind

import "github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"

// bindDistinct binds DISTINCT of s, after the items of the SELECT. sel is
// the SELECT part so far. This server does not run DISTINCT.
func (b *binder) bindDistinct(s *syntax.Select, _ *selectPart) error {
	if s.Distinct {
		return notBuilt("this server does not run DISTINCT")
	}
	return nil
}
