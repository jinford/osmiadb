package exec

import (
	"errors"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// runDropTable runs DROP TABLE [IF EXISTS] <table> [CASCADE]. It reads the
// names of the namespace and of the table, and the definition of the table,
// through Get, so the transaction reads the definition that it changes. It
// removes the name and the definition, and deletes the ranges of every key
// of the table: its rows, and the entries and the counters that begin with
// the ID of the table. No object depends on a table, so CASCADE removes the
// same. With IF EXISTS, a table that does not exist leaves the catalog as it
// is. DDL has no count.
func runDropTable(r *run, s *syntax.DropTable) (Result, error) {
	t, _, err := table(s.Name, reads(r.tx))
	if err != nil {
		if e, ok := errors.AsType[*dberr.Error](err); ok && s.IfExists && e.Reason() == reasons.ObjectNotFound {
			return Result{}, nil
		}
		return Result{}, err
	}
	ns, _, err := namespace(s.Name.Schema, r.tx.Catalog())
	if err != nil {
		return Result{}, err
	}
	access.DropTable(r.tx, ns, s.Name.Name.Name, t.ID)
	return Result{}, nil
}
