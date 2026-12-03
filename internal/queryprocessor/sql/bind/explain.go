package bind

import (
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// Explain is EXPLAIN <statement>: the statement, bound as it binds alone.
// The statement does not run: EXPLAIN shows how it reads the tables.
type Explain struct {
	Statement Statement
}

func (*Explain) bound() {}

func init() { binders[syntax.KindExplain] = typed((*binder).bindExplain) }

// explainable holds the classes of the statements that EXPLAIN takes: the
// statements that read and write the rows of tables and the events of
// streams. EXPLAIN is a query itself, and takes no EXPLAIN.
var explainable = []syntax.Class{syntax.ClassQuery, syntax.ClassTableDML, syntax.ClassStreamDML}

// bindExplain binds EXPLAIN <statement>. The statement binds as it binds
// alone, with the same parameters, so EXPLAIN fails where the statement
// fails to bind. EXPLAIN of a statement of another class, and of EXPLAIN,
// fails with INVALID_REQUEST: the form of the request breaks the rule of
// EXPLAIN, whatever the names and the values.
func (b *binder) bindExplain(e *syntax.Explain) (Statement, error) {
	kind := e.Statement.Kind()
	if kind == syntax.KindExplain || !slices.Contains(explainable, kind.Class()) {
		//msgcheck:allow the name of the kind of the statement is a constant of the parser, such as CREATE TABLE
		return nil, dberr.New(reasons.InvalidRequest, "EXPLAIN takes a query, or a statement that writes rows or events, and "+kind.String()+" is none of them")
	}
	s, err := b.statement(e.Statement)
	if err != nil {
		return nil, err
	}
	return &Explain{Statement: s}, nil
}
