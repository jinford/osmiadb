package access

import (
	"errors"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/typestest"
)

// definitions is a catalog that holds the definitions of tables, and no
// name.
type definitions map[catalog.ObjectID]*catalog.Table

func (d definitions) Name(catalog.ObjectID, string) (catalog.NameTarget, bool, error) {
	return catalog.NameTarget{}, false, nil
}

func (d definitions) Descriptor(id catalog.ObjectID) (catalog.Descriptor, bool, error) {
	t, ok := d[id]
	if !ok {
		return nil, false, nil
	}
	return t, true, nil
}

// wantReason fails the test when err is not the error want of the list.
func wantReason(t *testing.T, what string, err error, want reasons.Error) {
	t.Helper()
	e, ok := errors.AsType[*dberr.Error](err)
	if !ok || e.Reason() != want {
		t.Errorf("%s = %v, want the error %s", what, err, want.Reason())
	}
}

// changed returns a copy of the definition of tbl without its column note
// (ID 5), and with the new column extra (ID 6) of the type typ before the
// others.
func changed(tbl Table, typ types.Type) *catalog.Table {
	def := *tbl.Def
	def.Columns = slices.Insert(slices.Clone(def.Columns[:4]), 0, catalog.Column{ID: 6, Name: "extra", Type: typ})
	def.MaxColumnID = 6
	return &def
}

// A table builds the key and the value of a row again with another
// definition of the table in a catalog: the same bytes with the same
// definition, and with another one, the encoding of the values of the
// columns with the same IDs, and NULL in a new column. A put checks the row
// as Encode does. The delete of a row builds the key only, so it builds where
// the row breaks a check of the new definition.
func TestARowBuildsAgainWithTheDefinitionOfItsTable(t *testing.T) {
	tbl := accounts(t, 9)
	values := []types.Value{types.Int64Value(4), types.StringValue("o"), types.Int64Value(10), types.BoolValue(true), types.StringValue("n")}
	row, err := Encode(tbl, values)
	if err != nil {
		t.Fatal(err)
	}
	nullable := changed(tbl, typestest.Nullable(types.Of(types.Int64)))
	moved, err := Encode(Table{Def: nullable, Name: tbl.Name}, []types.Value{types.Null(), values[0], values[1], values[2], values[3]})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name       string
		def        *catalog.Table
		key, value []byte
		// putFails is the error of the put, or the zero reason.
		putFails reasons.Error
	}{
		{name: "the same definition", def: tbl.Def, key: row.key, value: row.value},
		{name: "a dropped column and a new one", def: nullable, key: moved.key, value: moved.value},
		{name: "a new column that does not allow NULL", def: changed(tbl, types.Of(types.Int64)), key: moved.key, putFails: reasons.NotNullViolation},
	} {
		in := definitions{9: c.def}
		key, value, err := (*rows)(&tbl).BuildPut(in, row.key, row.value)
		switch {
		case c.putFails != (reasons.Error{}):
			wantReason(t, c.name+": the put", err, c.putFails)
		case err != nil || string(key) != string(c.key) || string(value) != string(c.value):
			t.Errorf("%s: the put builds %x, %x, %v; want %x, %x", c.name, key, value, err, c.key, c.value)
		}
		key, err = (*rows)(&tbl).BuildDelete(in, row.key)
		if err != nil || string(key) != string(c.key) {
			t.Errorf("%s: the delete builds %x, %v; want %x", c.name, key, err, c.key)
		}
	}
	_, _, err = (*rows)(&tbl).BuildPut(definitions{}, row.key, row.value)
	wantReason(t, "a put after the drop of the table", err, reasons.ObjectNotFound)
	_, err = (*rows)(&tbl).BuildDelete(definitions{}, row.key)
	wantReason(t, "a delete after the drop of the table", err, reasons.ObjectNotFound)
}
