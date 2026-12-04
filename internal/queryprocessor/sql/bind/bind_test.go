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
	for _, c := range []catalog.Column{{Name: "id", Type: types.Of(types.Int64)}, {Name: "name", Type: types.Of(types.String)}} {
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
// only uses, and reads for the others, and with the types of parameters.
func bindIn(t *testing.T, sql string, uses, reads catalog.Reader, params ...types.Type) (Statement, error) {
	t.Helper()
	p, perr := syntax.Parse(sql)
	if perr != nil {
		t.Fatalf("parse %q: %v", sql, perr)
	}
	return Bind(p, Catalog{Uses: uses, Reads: reads}, Request{Params: params})
}

// reasonOf returns the reason of err, or the empty reason when err is no
// error of the DB.
func reasonOf(err error) reasons.Error {
	if e, ok := errors.AsType[*dberr.Error](err); ok {
		return e.Reason()
	}
	return reasons.Error{}
}

// Bind takes the type of a parameter from the type that the request gives:
// the same statement binds or fails by the type alone.
func TestBindTakesTheTypesOfTheParametersFromTheRequest(t *testing.T) {
	var n int
	c := oneTable{t: items(t), reads: &n}
	const sql = "SELECT id FROM t WHERE name = ?"
	for _, c2 := range []struct {
		typ  types.Type
		want reasons.Error
	}{
		{typ: types.Of(types.String)},
		{typ: types.Type{}},
		{typ: types.Of(types.Int64), want: reasons.TypeMismatch},
	} {
		_, err := bindIn(t, sql, c, c, c2.typ)
		if got := reasonOf(err); got != c2.want || (err == nil) != (c2.want == reasons.Error{}) {
			t.Errorf("bind of %q with a parameter of the type %v: %v, want the reason %v", sql, c2.typ, err, c2.want)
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
		{sql: "INSERT INTO t (id, name) VALUES (1, 'a')", uses: true},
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
			for _, item := range s.From {
				tables = append(tables, *item.Source.(*Table))
			}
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

// FOR TENANT of TRUNCATE TABLE and the tenant ID of PURGE TENANT take a
// STRING or an INT64 that reads no column, or a NULL, which fails when the
// statement runs. FOR TENANT on a table without TENANT BY fails with
// INVALID_REQUEST, and on a missing table with OBJECT_NOT_FOUND.
func TestTheTenantIDOfTruncateAndPurgeIsAStringOrAnInt64(t *testing.T) {
	tenanted := items(t)
	tenanted.TenantColumn = 2
	var n int
	for _, c := range []struct {
		sql    string
		table  *catalog.Table
		params []types.Type
		want   reasons.Error
	}{
		{sql: "TRUNCATE TABLE t FOR TENANT 'tenant_42'", table: tenanted},
		{sql: "TRUNCATE TABLE t FOR TENANT 42", table: tenanted},
		{sql: "TRUNCATE TABLE t FOR TENANT ?", table: tenanted, params: []types.Type{{}}},
		{sql: "TRUNCATE TABLE t FOR TENANT TRUE", table: tenanted, want: reasons.TypeMismatch},
		{sql: "TRUNCATE TABLE t FOR TENANT ?", table: tenanted, params: []types.Type{types.Of(types.Bool)}, want: reasons.TypeMismatch},
		{sql: "TRUNCATE TABLE t FOR TENANT name", table: tenanted, want: reasons.ObjectNotFound},
		{sql: "TRUNCATE TABLE t FOR TENANT 'tenant_42'", table: items(t), want: reasons.InvalidRequest},
		{sql: "TRUNCATE TABLE u FOR TENANT 'tenant_42'", table: tenanted, want: reasons.ObjectNotFound},
		{sql: "TRUNCATE TABLE u", table: items(t), want: reasons.ObjectNotFound},
		{sql: "PURGE TENANT 'tenant_42'", table: items(t)},
		{sql: "PURGE TENANT 7", table: items(t)},
		{sql: "PURGE TENANT ?", table: items(t), params: []types.Type{types.Of(types.String)}},
		{sql: "PURGE TENANT FALSE", table: items(t), want: reasons.TypeMismatch},
	} {
		cat := oneTable{t: c.table, reads: &n}
		s, err := bindIn(t, c.sql, cat, cat, c.params...)
		if reasonOf(err) != c.want || (err == nil) != (c.want == reasons.Error{}) {
			t.Errorf("bind %q: %v, want the reason %v", c.sql, err, c.want)
			continue
		}
		switch s := s.(type) {
		case *TruncateTable:
			if s.Tenant == nil {
				t.Errorf("bind %q has no tenant ID", c.sql)
			}
		case *PurgeTenant:
			if s.Tenant == nil {
				t.Errorf("bind %q has no tenant ID", c.sql)
			}
		}
	}
}
