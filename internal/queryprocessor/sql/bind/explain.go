package bind

import (
	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/gen/defs/statements"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// Explain is EXPLAIN <statement>: the statement, bound as it binds alone.
// The statement does not run: EXPLAIN shows how it reads the tables.
type Explain struct {
	Statement Statement
}

func (*Explain) bound() {}

// bindExplain binds EXPLAIN <statement>. The statement binds as it binds
// alone, with the same parameters, so EXPLAIN fails where the statement
// fails to bind. EXPLAIN of a statement of a class that EXPLAIN does not
// take fails with INVALID_REQUEST: the form of the request breaks the rule
// of EXPLAIN, whatever the names and the values. EXPLAIN is a query itself,
// and takes no EXPLAIN: an EXPLAIN reads no table, so an EXPLAIN of it would
// show nothing.
func (b *binder) bindExplain(e *syntax.Explain) (Statement, error) {
	kind := e.Statement.Kind()
	if kind == statements.Explain {
		return nil, dberr.New(reasons.InvalidRequest, "EXPLAIN takes no EXPLAIN")
	}
	if !kind.Class().Explain() {
		//msgcheck:allow the names of the kind and of its class are constants of the list of the statements, such as CREATE TABLE and DDL
		return nil, dberr.New(reasons.InvalidRequest, "EXPLAIN takes no "+kind.Name()+", which is a statement of the class "+kind.Class().Title())
	}
	prevQuery := b.query
	if !kind.Class().Sends(statements.RpcQuery) {
		b.query = false
	}
	s, err := b.statement(e.Statement)
	b.query = prevQuery
	if err != nil {
		return nil, err
	}
	return &Explain{Statement: s}, nil
}
