package access

import (
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// Each statement that writes a definition checks the size of the catalog:
// on a catalog at the limit, CREATE SCHEMA and CREATE TABLE fail with
// SIZE_LIMIT_EXCEEDED and write nothing. A drop makes the catalog smaller,
// so it runs, and then the new objects fit.
func TestEveryDefinitionCountsInTheSizeOfTheCatalog(t *testing.T) {
	m := &memTxn{keys: map[string][]byte{}}
	m.Put(catalog.DescriptorKey(catalog.PublicID), nil)
	filler := catalog.NewTable(5)
	m.Put(catalog.DescriptorKey(filler.ID), make([]byte, catalog.MaxBytes))
	m.Put(catalog.NameKey(catalog.PublicID, "filler"), nil)

	tbl := catalog.NewTable(7)
	id, err := tbl.AddColumn("id", types.Of(types.Int64))
	if err != nil {
		t.Fatal(err)
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{id}); err != nil {
		t.Fatal(err)
	}
	ns := &catalog.Namespace{ID: 6}
	wantReason(t, "CREATE SCHEMA on a full catalog", CreateNamespace(m, "s", ns), reasons.SizeLimitExceeded)
	wantReason(t, "CREATE TABLE on a full catalog", CreateTable(m, catalog.PublicID, "t", tbl), reasons.SizeLimitExceeded)
	if len(m.keys) != 3 {
		t.Fatalf("the failed statements left %d keys, want the 3 keys before them", len(m.keys))
	}

	DropTable(m, catalog.PublicID, "filler", filler.ID)
	if err := CreateNamespace(m, "s", ns); err != nil {
		t.Errorf("CREATE SCHEMA after the drop: %v", err)
	}
	if err := CreateTable(m, catalog.PublicID, "t", tbl); err != nil {
		t.Errorf("CREATE TABLE after the drop: %v", err)
	}
}
