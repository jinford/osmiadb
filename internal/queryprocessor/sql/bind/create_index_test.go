package bind

import (
	"errors"
	"maps"
	"testing"

	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// noObjects is a catalog with no object: the catalog at the snapshot of a
// transaction that created every table that it reads.
type noObjects struct{}

func (noObjects) Name(catalog.ObjectID, string) (catalog.NameTarget, bool, error) {
	return catalog.NameTarget{}, false, nil
}

func (noObjects) Descriptor(catalog.ObjectID) (catalog.Descriptor, bool, error) {
	return nil, false, nil
}

// bindCreateIndexIn binds the CREATE INDEX sql on the table items, which
// Reads gives, with the catalog snapshot at the snapshot of the
// transaction. It returns the statement and the number of the reads of
// Uses.
func bindCreateIndexIn(t *testing.T, sql string, tbl *catalog.Table, snapshot catalog.Reader) (Statement, int, error) {
	t.Helper()
	p, perr := syntax.Parse(sql)
	if perr != nil {
		t.Fatalf("parse %q: %v", sql, perr)
	}
	var nUses, nReads int
	s, err := Bind(p, Catalog{Uses: oneTable{t: tbl, reads: &nUses}, Reads: oneTable{t: tbl, reads: &nReads}, Snapshot: snapshot}, Request{})
	return s, nUses, err
}

// CREATE INDEX reads the table through Reads. On a table that the snapshot
// of the transaction does not have, it binds to the definition with the new
// index, and the definition that it read stays as it was. On a table of the
// snapshot, a job would build the index, so it fails with UNIMPLEMENTED,
// with or without IN BACKGROUND. On a table of the transaction, IN
// BACKGROUND fails with INVALID_REQUEST.
func TestCreateIndexBuildsAtOnceOnATableOfItsTransaction(t *testing.T) {
	tbl := items(t)
	s, nUses, err := bindCreateIndexIn(t, "CREATE INDEX by_name ON t (name DESC, id)", tbl, noObjects{})
	if err != nil {
		t.Fatalf("bind CREATE INDEX: %v", err)
	}
	ci, ok := s.(*CreateIndex)
	if !ok {
		t.Fatalf("bind CREATE INDEX = %#v, want *CreateIndex", s)
	}
	ix, found := ci.Table.Def.IndexByName("by_name")
	if !found || ci.Index != ix.ID || ix.ID != 1 || len(ix.Columns) != 2 || ix.Columns[0] != (catalog.IndexColumn{ID: 2, Descending: true}) || ix.Columns[1] != (catalog.IndexColumn{ID: 1}) {
		t.Errorf("the definition of CREATE INDEX has the index %+v of the ID %d, want by_name (name DESC, id) with the ID 1", ix, ci.Index)
	}
	if ci.Table.Name != "public.t" || ci.Table.Schema != "public" || ci.Table.Object != "t" {
		t.Errorf("CREATE INDEX binds the table %+v, want public.t", ci.Table)
	}
	if len(tbl.Indexes) != 0 || tbl.MaxIndexID != 0 {
		t.Errorf("the definition that CREATE INDEX read has the indexes %+v after the bind, want none", tbl.Indexes)
	}
	if nUses != 0 {
		t.Errorf("CREATE INDEX read the catalog Uses %d times, want only Reads", nUses)
	}
	for _, c := range []struct {
		sql      string
		snapshot catalog.Reader
		want     reasons.Error
	}{
		{"CREATE INDEX by_name ON t (name)", oneTable{t: tbl, reads: new(int)}, reasons.Unimplemented},
		{"CREATE INDEX by_name ON t (name) IN BACKGROUND", oneTable{t: tbl, reads: new(int)}, reasons.Unimplemented},
		{"CREATE INDEX by_name ON t (name) IN BACKGROUND", noObjects{}, reasons.InvalidRequest},
	} {
		_, _, err := bindCreateIndexIn(t, c.sql, tbl, c.snapshot)
		if got := reasonOf(err); got != c.want {
			t.Errorf("bind %q = %v, want the reason %v", c.sql, err, c.want)
		}
	}
}

// The name of a constraint that CONSTRAINT gives follows the rule of the
// names of objects, does not begin with "_", and is the name of no
// constraint of the table, or else gives OBJECT_ALREADY_EXISTS with the
// type constraint and the name after the name of the table. Without
// CONSTRAINT, the constraint has the name that the DB gives.
func TestTheNameOfAConstraintIsCheckedAndUnique(t *testing.T) {
	tbl := items(t)
	if got, err := constraintName(tbl, nil, "_name_key", "t", "public.t"); err != nil || got != "_name_key" {
		t.Errorf("constraintName with no name = %q, %v; want the given name", got, err)
	}
	if got, err := constraintName(tbl, &syntax.Ident{Name: "name_unique"}, "_name_key", "t", "public.t"); err != nil || got != "name_unique" {
		t.Errorf("constraintName of a free name = %q, %v", got, err)
	}
	for name, want := range map[string]reasons.Error{
		"_mine":  reasons.InvalidValue,
		"Upper":  reasons.InvalidValue,
		"1digit": reasons.InvalidValue,
		"_pkey":  reasons.InvalidValue,
	} {
		if _, err := constraintName(tbl, &syntax.Ident{Name: name}, "_x", "t", "public.t"); reasonOf(err) != want {
			t.Errorf("constraintName(%q) = %v, want the reason %v", name, err, want)
		}
	}
	if _, err := tbl.AddCheck("positive", catalog.Expression{SQL: "id > 0"}); err != nil {
		t.Fatal(err)
	}
	_, err := constraintName(tbl, &syntax.Ident{Name: "positive"}, "_x", "t", "public.t")
	e, ok := errors.AsType[*dberr.Error](err)
	if !ok || e.Reason() != reasons.ObjectAlreadyExists {
		t.Fatalf("constraintName of the name of a constraint of the table = %v, want OBJECT_ALREADY_EXISTS", err)
	}
	m, err := connectproto.UnmarshalErrorDetail(e.Wire("").Details()[0])
	if err != nil {
		t.Fatal(err)
	}
	if got, want := m.(*errdetails.ErrorInfo).GetMetadata(), map[string]string{"objectType": "constraint", "objectName": "t.positive"}; !maps.Equal(got, want) {
		t.Errorf("OBJECT_ALREADY_EXISTS of a constraint has the metadata %v, want %v", got, want)
	}
}
