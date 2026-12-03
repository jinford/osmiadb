package bind

import "github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"

// bindExplain binds EXPLAIN <statement>. This server does not run EXPLAIN.
func (b *binder) bindExplain(*syntax.Explain) (Statement, error) {
	return nil, notBuilt("this server does not run EXPLAIN")
}
