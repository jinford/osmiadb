package access

import (
	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
)

// CreateTable writes the definition of the new table t, and its name name in
// the namespace ns.
func CreateTable(tx Txn, ns catalog.ObjectID, name string, t *catalog.Table) error {
	descriptor, err := catalog.EncodeDescriptor(t)
	if err != nil {
		return err
	}
	target, err := catalog.EncodeNameTarget(t.Object())
	if err != nil {
		return err
	}
	tx.Put(catalog.DescriptorKey(t.ID), descriptor)
	tx.Put(catalog.NameKey(ns, name), target)
	return nil
}

// DropTable removes the name name of the table id in the namespace ns, its
// definition, and every key of the table: its rows, and the entries and the
// counters that begin with the ID of the table.
func DropTable(tx Txn, ns catalog.ObjectID, name string, id catalog.ObjectID) {
	tx.Delete(catalog.NameKey(ns, name))
	tx.Delete(catalog.DescriptorKey(id))
	for _, span := range TableSpans(id) {
		tx.DeleteRange(span.Start, span.End)
	}
}

// TruncateTable removes the rows of t that the statement writes, with the
// index entries and the unique entries of the rows: in a table with a tenant
// column and a transaction with a tenant ID, the rows of that tenant, and
// otherwise every row of t, of every tenant. A table has no index and no
// unique constraint but its primary key, so the rows of one tenant are one
// range. The counters of the AUTO_INCREMENT columns stay.
func TruncateTable(tx Txn, t Table) error {
	s, ok := t.Tenant.Get()
	if !ok || !t.Def.HasTenant() {
		for _, span := range rowSpans(t.Def.ID) {
			tx.DeleteRange(span.Start, span.End)
		}
		return nil
	}
	span, err := keyspace.TableRowSpan(uint64(t.Def.ID), keyspace.ForTenant(s).Scope())
	if err != nil {
		return err
	}
	tx.DeleteRange(span.Start, span.End)
	return nil
}

// RowSpan returns the span of the keys of the rows of the table id, of every
// tenant.
func RowSpan(id catalog.ObjectID) keyspace.Span { return keyspace.TableRowGroupSpan(uint64(id)) }

// TableSpans returns the spans that hold every key of the table id: the
// rows, the index entries, the unique entries, and the counters of the
// AUTO_INCREMENT columns, in that order. They hold no key of another table,
// and the keys of every tenant.
func TableSpans(id catalog.ObjectID) []keyspace.Span {
	return append(rowSpans(id), keyspace.AutoIncrementGroupSpan(uint64(id)))
}

// rowSpans returns the spans of the rows, the index entries, and the unique
// entries of the table id, of every tenant, in that order.
func rowSpans(id catalog.ObjectID) []keyspace.Span {
	return []keyspace.Span{
		keyspace.TableRowGroupSpan(uint64(id)),
		keyspace.IndexEntryGroupSpan(uint64(id)),
		keyspace.UniqueEntryGroupSpan(uint64(id)),
	}
}
