package exec

import (
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// pairs returns the table with the object ID 7:
//
//	a INT64, b STRING, c INT64, PRIMARY KEY (a, b)
func pairs(t *testing.T) *catalog.Table {
	t.Helper()
	tbl := catalog.NewTable(7)
	for _, c := range []catalog.Column{{Name: "a", Type: types.Type{Kind: types.Int64}}, {Name: "b", Type: types.Type{Kind: types.String}}, {Name: "c", Type: types.Type{Kind: types.Int64}}} {
		if _, err := tbl.AddColumn(c.Name, c.Type); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{1, 2}); err != nil {
		t.Fatal(err)
	}
	return tbl
}

// The range of the primary key that a statement reads takes the conditions
// of '=' on the first columns of the key, and then the conditions of '<',
// '<=', '>', and '>=' on the next column, from the outermost chain of AND.
// Another condition does not narrow the range.
func TestTheRangeOfAScanFollowsTheConditionsOnThePrimaryKey(t *testing.T) {
	tbl := pairs(t)
	i, s := types.Int64Value, types.StringValue
	after := func(v types.Value) access.Bound { return access.Bound{Value: v} }
	from := func(v types.Value) access.Bound { return access.Bound{Value: v, Inclusive: true} }
	for _, c := range []struct {
		where  string
		params []types.Value
		want   access.Range
		empty  bool
	}{
		{where: "TRUE"},
		{where: "a = 1", want: access.Range{Equal: []types.Value{i(1)}}},
		{where: "1 = a", want: access.Range{Equal: []types.Value{i(1)}}},
		{where: "a = 1 AND b = 'x'", want: access.Range{Equal: []types.Value{i(1), s("x")}}},
		{where: "b = 'x' AND a = 1 AND c = 3", want: access.Range{Equal: []types.Value{i(1), s("x")}}},
		{where: "a = 1 AND b > 'x'", want: access.Range{Equal: []types.Value{i(1)}, Lower: []access.Bound{after(s("x"))}}},
		{where: "a = 1 AND b >= 'x' AND b < 'z'", want: access.Range{Equal: []types.Value{i(1)}, Lower: []access.Bound{from(s("x"))}, Upper: []access.Bound{after(s("z"))}}},
		{where: "a > 1 AND a <= 5", want: access.Range{Lower: []access.Bound{after(i(1))}, Upper: []access.Bound{from(i(5))}}},
		{where: "5 >= a AND 1 < a", want: access.Range{Lower: []access.Bound{after(i(1))}, Upper: []access.Bound{from(i(5))}}},
		{where: "a > 1 AND a > ?", params: []types.Value{i(3)}, want: access.Range{Lower: []access.Bound{after(i(1)), after(i(3))}}},
		{where: "a > 1 AND b = 'x'", want: access.Range{Lower: []access.Bound{after(i(1))}}},
		{where: "a = 1 AND a = 2", want: access.Range{Equal: []types.Value{i(1)}}},
		{where: "a > 5 AND a < 3", want: access.Range{Lower: []access.Bound{after(i(5))}, Upper: []access.Bound{after(i(3))}}},
		{where: "b = 'x'"},
		{where: "a = 1 OR a = 2"},
		{where: "a = c"},
		{where: "c = 1"},
		{where: "a + 0 = 1"},
		{where: "NOT a = 1"},
		{where: "a != 1"},
		{where: "a = ?", params: []types.Value{types.Null()}, empty: true},
		{where: "a = 1 AND b < ?", params: []types.Value{types.Null()}, empty: true},
	} {
		p, perr := syntax.Parse("SELECT * FROM t WHERE " + c.where)
		if perr != nil {
			t.Fatalf("parse %q: %v", c.where, perr)
		}
		where := p.Statement.(*syntax.Query).Selects[0].Where
		r := &run{params: c.params}
		kr, err := r.chooseRange(where, &scope{rows: access.Table{Def: tbl, Name: "public.t"}, table: tbl, name: "public.t", short: "t", qualifiers: [][]string{{"t"}}})
		if err != nil {
			t.Fatalf("chooseRange(%q): %v", c.where, err)
		}
		got, ok, err := kr.values()
		if err != nil {
			t.Fatalf("the values of the range of %q: %v", c.where, err)
		}
		if ok == c.empty || ok && !sameRange(got, c.want) {
			t.Errorf("the range of %q = %+v, rows %v; want %+v, rows %v", c.where, got, ok, c.want, !c.empty)
		}
	}
}

// sameRange reports whether a and b have the same values and bounds.
func sameRange(a, b access.Range) bool {
	return slices.Equal(a.Equal, b.Equal) && slices.Equal(a.Lower, b.Lower) && slices.Equal(a.Upper, b.Upper)
}
