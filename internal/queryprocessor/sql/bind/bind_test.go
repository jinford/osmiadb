package bind

import (
	"errors"
	"testing"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// items returns the table with the object ID 7:
//
//	id INT64, name STRING, PRIMARY KEY (id)
func items(t *testing.T) *catalog.Table {
	t.Helper()
	tbl := catalog.NewTable(7)
	for _, c := range []catalog.Column{{Name: "id", Type: types.Type{Kind: types.Int64}}, {Name: "name", Type: types.Type{Kind: types.String}}} {
		if _, err := tbl.AddColumn(c.Name, c.Type); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{1}); err != nil {
		t.Fatal(err)
	}
	return tbl
}

// oneTable is a catalog with the namespace public and its table t alone.
// reads counts the reads of the catalog.
type oneTable struct {
	t     *catalog.Table
	reads *int
}

func (c oneTable) Name(ns catalog.ObjectID, name string) (catalog.NameTarget, bool, error) {
	*c.reads++
	switch {
	case ns == catalog.NoNamespace && name == catalog.PublicName:
		return catalog.NameTarget{Kind: catalog.KindNamespace, ID: catalog.PublicID}, true, nil
	case ns == catalog.PublicID && name == "t":
		return c.t.Object(), true, nil
	}
	return catalog.NameTarget{}, false, nil
}

func (c oneTable) Descriptor(id catalog.ObjectID) (catalog.Descriptor, bool, error) {
	*c.reads++
	if id == c.t.ID {
		return c.t, true, nil
	}
	return nil, false, nil
}

// bindIn binds sql with the catalog uses for the names that the statement
// only uses, and reads for the others, and with the kinds of parameters.
func bindIn(t *testing.T, sql string, uses, reads catalog.Reader, kinds ...types.Kind) (Statement, error) {
	t.Helper()
	p, perr := syntax.Parse(sql)
	if perr != nil {
		t.Fatalf("parse %q: %v", sql, perr)
	}
	return Bind(p, Catalog{Uses: uses, Reads: reads}, Request{Params: kinds})
}

// reasonOf returns the reason of err, or the empty reason when err is no
// error of the DB.
func reasonOf(err error) reasons.Error {
	if e, ok := errors.AsType[*dberr.Error](err); ok {
		return e.Reason()
	}
	return reasons.Error{}
}

// Bind takes the type of a parameter from the kind that the request gives:
// the same statement binds or fails by the kind alone.
func TestBindTakesTheTypesOfTheParametersFromTheRequest(t *testing.T) {
	var n int
	c := oneTable{t: items(t), reads: &n}
	const sql = "SELECT id FROM t WHERE name = ?"
	for _, c2 := range []struct {
		kind types.Kind
		want reasons.Error
	}{
		{kind: types.String},
		{kind: 0},
		{kind: types.Int64, want: reasons.TypeMismatch},
	} {
		_, err := bindIn(t, sql, c, c, c2.kind)
		if got := reasonOf(err); got != c2.want || (err == nil) != (c2.want == reasons.Error{}) {
			t.Errorf("bind of %q with a parameter of the kind %v: %v, want the reason %v", sql, c2.kind, err, c2.want)
		}
	}
}

// A statement that only uses a table reads its name from Uses, and DDL
// reads the names that it changes or checks from Reads. Each table gets the
// tenant ID of the request, which is none here.
func TestBindReadsTheNamesThatDDLChangesFromReads(t *testing.T) {
	tbl := items(t)
	for _, c := range []struct {
		sql  string
		uses bool
	}{
		{sql: "SELECT * FROM t", uses: true},
		{sql: "INSERT INTO t VALUES (1, 'a')", uses: true},
		{sql: "UPDATE t SET name = 'b'", uses: true},
		{sql: "DELETE FROM t", uses: true},
		{sql: "TRUNCATE TABLE t", uses: true},
		{sql: "CREATE TABLE u (id INT64, PRIMARY KEY (id))"},
		{sql: "DROP TABLE t"},
	} {
		var nUses, nReads int
		s, err := bindIn(t, c.sql, oneTable{t: tbl, reads: &nUses}, oneTable{t: tbl, reads: &nReads})
		if err != nil {
			t.Fatalf("bind %q: %v", c.sql, err)
		}
		if got := nReads == 0; got != c.uses {
			t.Errorf("%q: %d reads of Uses and %d of Reads", c.sql, nUses, nReads)
		}
		var tables []Table
		switch s := s.(type) {
		case *Select:
			tables = append(tables, *s.Table)
		case *Insert:
			tables = append(tables, s.Table)
		case *Update:
			tables = append(tables, s.Table)
		case *Delete:
			tables = append(tables, s.Table)
		case *TruncateTable:
			tables = append(tables, s.Table)
		}
		for _, tb := range tables {
			if tb.Tenant != (tenant.ID{}) || tb.Name != "public.t" || tb.Schema != "public" || tb.Object != "t" {
				t.Errorf("%q binds the table %+v, want public.t with no tenant", c.sql, tb)
			}
		}
	}
}

// CREATE TABLE IF NOT EXISTS of a used name and DROP TABLE IF EXISTS of a
// missing table bind to Nothing. Without IF, they fail.
func TestDDLOfANameThatIsUsedOrMissingBindsToNothingWithIf(t *testing.T) {
	var n int
	c := oneTable{t: items(t), reads: &n}
	for sql, want := range map[string]reasons.Error{
		"CREATE TABLE IF NOT EXISTS t (id INT64, PRIMARY KEY (id))": {},
		"DROP TABLE IF EXISTS u":                                    {},
		"CREATE TABLE t (id INT64, PRIMARY KEY (id))":               reasons.ObjectAlreadyExists,
		"DROP TABLE u": reasons.ObjectNotFound,
	} {
		s, err := bindIn(t, sql, c, c)
		if got := reasonOf(err); got != want {
			t.Errorf("bind %q: %v, want the reason %v", sql, err, want)
		}
		if _, nothing := s.(*Nothing); err == nil && !nothing {
			t.Errorf("bind %q = %#v, want Nothing", sql, s)
		}
	}
}

// TRUNCATE TABLE of a missing table fails with OBJECT_NOT_FOUND. FOR TENANT
// and PURGE TENANT fail with UNIMPLEMENTED, also on a missing table.
func TestTruncateBindsOnlyWithoutATenant(t *testing.T) {
	var n int
	c := oneTable{t: items(t), reads: &n}
	for sql, want := range map[string]reasons.Error{
		"TRUNCATE TABLE u":                        reasons.ObjectNotFound,
		"TRUNCATE TABLE t FOR TENANT 'tenant_42'": reasons.Unimplemented,
		"TRUNCATE TABLE u FOR TENANT 'tenant_42'": reasons.Unimplemented,
		"PURGE TENANT 'tenant_42'":                reasons.Unimplemented,
	} {
		if _, err := bindIn(t, sql, c, c); reasonOf(err) != want {
			t.Errorf("bind %q: %v, want the reason %v", sql, err, want)
		}
	}
}
