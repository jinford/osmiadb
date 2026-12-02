package exec

import (
	"errors"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/txn"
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
	r.tx.Delete(catalog.NameKey(ns, s.Name.Name.Name))
	r.tx.Delete(catalog.DescriptorKey(t.ID))
	for _, span := range catalog.TableSpans(t.ID) {
		r.tx.DeleteRange(span.Start, span.End)
	}
	return Result{}, nil
}

// tableExists is the condition that the table with the object ID id, whose
// name with its namespace is name, still exists at the commit. A
// transaction that wrote rows of the table, which another transaction
// dropped after its snapshot, fails with OBJECT_NOT_FOUND.
type tableExists struct {
	id   catalog.ObjectID
	name string
}

// Check returns OBJECT_NOT_FOUND when state has no definition of the table.
func (c tableExists) Check(state txn.State) error {
	_, found, err := state.Get(catalog.DescriptorKey(c.id))
	if err != nil {
		return err
	}
	if !found {
		return notFound("table", c.name)
	}
	return nil
}

// wroteRows adds to the transaction the condition that the table t, whose
// name with its namespace is name, still exists at the commit. A statement
// calls it after it wrote rows of t. A table that the transaction created
// needs no condition, because no other transaction sees it before the
// commit. The transaction wrote the definition of such a table.
func (r *run) wroteRows(t *catalog.Table, name string) {
	if !r.tx.Wrote(catalog.DescriptorKey(t.ID)) {
		r.tx.Require(tableExists{id: t.ID, name: name})
	}
}
