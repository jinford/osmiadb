package access

import (
	"cmp"
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// seed is the seed of the values that the tests choose, so that each run
// checks the same values.
const seed = 0x636174616c6f67

var (
	int64Type    = types.Type{Kind: types.Int64}
	stringType   = types.Type{Kind: types.String}
	boolType     = types.Type{Kind: types.Bool}
	nullString   = types.Type{Kind: types.String, Nullable: true}
	nullInt64    = types.Type{Kind: types.Int64, Nullable: true}
	nullBoolType = types.Type{Kind: types.Bool, Nullable: true}
)

// accounts returns a table with the ID id, with a primary key of one INT64
// column, and a column of each type after it:
//
//	id INT64 (1), owner STRING (2), balance INT64 (3), active BOOL (4),
//	note Nullable(STRING) (5), PRIMARY KEY (id)
func accounts(t testing.TB, id catalog.ObjectID) Table {
	t.Helper()
	tbl := catalog.NewTable(id)
	for _, c := range []catalog.Column{{Name: "id", Type: int64Type}, {Name: "owner", Type: stringType}, {Name: "balance", Type: int64Type}, {Name: "active", Type: boolType}, {Name: "note", Type: nullString}} {
		if _, err := tbl.AddColumn(c.Name, c.Type); err != nil {
			t.Fatalf("AddColumn(%q): %v", c.Name, err)
		}
	}
	if err := tbl.SetPrimaryKey("accounts_pk", []catalog.ColumnID{1}); err != nil {
		t.Fatalf("SetPrimaryKey: %v", err)
	}
	return Table{Def: tbl, Name: "public.accounts"}
}

// composite returns a table with the ID id, with a primary key of three
// columns of three types:
//
//	region STRING (1), flag BOOL (2), n INT64 (3), v Nullable(BOOL) (4),
//	w Nullable(INT64) (5), PRIMARY KEY (region, flag, n)
func composite(t testing.TB, id catalog.ObjectID) Table {
	t.Helper()
	tbl := catalog.NewTable(id)
	for _, c := range []catalog.Column{{Name: "region", Type: stringType}, {Name: "flag", Type: boolType}, {Name: "n", Type: int64Type}, {Name: "v", Type: nullBoolType}, {Name: "w", Type: nullInt64}} {
		if _, err := tbl.AddColumn(c.Name, c.Type); err != nil {
			t.Fatalf("AddColumn(%q): %v", c.Name, err)
		}
	}
	if err := tbl.SetPrimaryKey("composite_pk", []catalog.ColumnID{1, 2, 3}); err != nil {
		t.Fatalf("SetPrimaryKey: %v", err)
	}
	return Table{Def: tbl, Name: "public.composite"}
}

// gaps returns a table whose columns are not in the order of their IDs, and
// whose highest IDs are above the IDs of its columns and its constraint, as
// after columns and constraints were dropped. Its primary key is not in the
// order of the columns either.
func gaps(id catalog.ObjectID) Table {
	return Table{Name: "public.gaps", Def: &catalog.Table{
		ID: id,
		Columns: []catalog.Column{
			{ID: 7, Name: "c7", Type: nullInt64},
			{ID: 2, Name: "c2", Type: stringType},
			{ID: 9, Name: "c9", Type: int64Type},
			{ID: 4, Name: "c4", Type: boolType},
		},
		PrimaryKey:      catalog.PrimaryKey{ID: 4, Name: "gaps_pk", Columns: []catalog.ColumnID{9, 2}},
		KeyVersion:      catalog.KeyVersion1,
		MaxColumnID:     11,
		MaxIndexID:      3,
		MaxConstraintID: 5,
	}}
}

// someStrings are STRING values with the bytes 00 and 01, which the encoding
// of a string in a key treats apart, and with characters of more than one
// byte.
var someStrings = []string{"", "\x00", "\x00\x00", "\x01", "a", "a\x00", "a\x00b", "a\x01", "ab", "b", "é", "ÿ", "\U0010ffff"}

// someInt64s are INT64 values at the edges of the encodings.
var someInt64s = []int64{math.MinInt64, -1 << 32, -129, -128, -1, 0, 1, 63, 64, 127, 128, 1 << 32, math.MaxInt64}

// randomValue returns a value of the type typ from r. It returns NULL for
// one of four values of a type that allows NULL.
func randomValue(r *rand.Rand, typ types.Type) types.Value {
	if typ.Nullable && r.IntN(4) == 0 {
		return types.Null()
	}
	switch typ.Kind {
	case types.Int64:
		if r.IntN(2) == 0 {
			return types.Int64Value(someInt64s[r.IntN(len(someInt64s))])
		}
		return types.Int64Value(int64(r.Uint64()) >> r.IntN(64))
	case types.String:
		s := ""
		for range r.IntN(4) {
			s += someStrings[r.IntN(len(someStrings))]
		}
		return types.StringValue(s)
	case types.Bool:
		return types.BoolValue(r.IntN(2) == 0)
	}
	panic("the test has no value of the type " + typ.String())
}

// randomRow returns a row of tbl from r.
func randomRow(r *rand.Rand, tbl Table) []types.Value {
	row := make([]types.Value, len(tbl.Def.Columns))
	for i, c := range tbl.Def.Columns {
		row[i] = randomValue(r, c.Type)
	}
	return row
}

// primaryKey returns the values of the primary key of tbl in row.
func primaryKey(tbl Table, row []types.Value) []types.Value {
	pk := make([]types.Value, len(tbl.Def.PrimaryKey.Columns))
	for i, id := range tbl.Def.PrimaryKey.Columns {
		pos, _ := tbl.Def.ColumnIndex(id)
		pk[i] = row[pos]
	}
	return pk
}

// compareValues compares two values of one kind, in the order of SQL.
func compareValues(a, b types.Value) int {
	switch a.Kind() {
	case types.Int64:
		return cmp.Compare(a.AsInt64(), b.AsInt64())
	case types.String:
		return strings.Compare(a.AsString(), b.AsString())
	case types.Bool:
		return cmp.Compare(boolInt(a.AsBool()), boolInt(b.AsBool()))
	}
	panic("the test compares no value of the kind " + a.Kind().String())
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// sign returns -1, 0, or 1, the sign of n.
func sign(n int) int { return cmp.Compare(n, 0) }
