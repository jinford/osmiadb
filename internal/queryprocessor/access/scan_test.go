package access

import (
	"bytes"
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// pairs returns the table with the object ID 7:
//
//	a INT64, b STRING, c INT64, PRIMARY KEY (a, b)
func pairs(t *testing.T) Table {
	t.Helper()
	tbl := catalog.NewTable(7)
	for _, c := range []catalog.Column{{Name: "a", Type: int64Type}, {Name: "b", Type: stringType}, {Name: "c", Type: int64Type}} {
		if _, err := tbl.AddColumn(c.Name, c.Type); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{1, 2}); err != nil {
		t.Fatal(err)
	}
	return Table{Def: tbl, Name: "public.t"}
}

// The keys of a range begin at the rows whose primary key begins with the
// values of Equal, and each bound moves an end inward: an inclusive bound to
// the first or the last row with its value, and another bound past them.
func TestTheKeysOfARangeFollowItsValuesAndBounds(t *testing.T) {
	tbl := pairs(t)
	span := func(vs ...types.Value) [2][]byte {
		s, err := tbl.keySpan(vs)
		if err != nil {
			t.Fatal(err)
		}
		return [2][]byte{s.Start, s.End}
	}
	i, s := types.Int64Value, types.StringValue
	after := func(v types.Value) Bound { return Bound{Value: v} }
	from := func(v types.Value) Bound { return Bound{Value: v, Inclusive: true} }
	all := span()
	for _, c := range []struct {
		name  string
		r     Range
		want  [2][]byte
		empty bool
	}{
		{name: "no value", want: all},
		{name: "a = 1", r: Range{Equal: []types.Value{i(1)}}, want: span(i(1))},
		{name: "a = 1, b = 'x'", r: Range{Equal: []types.Value{i(1), s("x")}}, want: span(i(1), s("x"))},
		{name: "a = 1, b > 'x'", r: Range{Equal: []types.Value{i(1)}, Lower: []Bound{after(s("x"))}}, want: [2][]byte{span(i(1), s("x"))[1], span(i(1))[1]}},
		{name: "a = 1, 'x' <= b < 'z'", r: Range{Equal: []types.Value{i(1)}, Lower: []Bound{from(s("x"))}, Upper: []Bound{after(s("z"))}}, want: [2][]byte{span(i(1), s("x"))[0], span(i(1), s("z"))[0]}},
		{name: "1 < a <= 5", r: Range{Lower: []Bound{after(i(1))}, Upper: []Bound{from(i(5))}}, want: [2][]byte{span(i(1))[1], span(i(5))[1]}},
		{name: "a > 1 and a > 3", r: Range{Lower: []Bound{after(i(1)), after(i(3))}}, want: [2][]byte{span(i(3))[1], all[1]}},
		{name: "a < 5 and a <= 3", r: Range{Upper: []Bound{after(i(5)), from(i(3))}}, want: [2][]byte{all[0], span(i(3))[1]}},
		{name: "a > 5 and a < 3", r: Range{Lower: []Bound{after(i(5))}, Upper: []Bound{after(i(3))}}, empty: true},
		{name: "a >= 5 and a < 5", r: Range{Lower: []Bound{from(i(5))}, Upper: []Bound{after(i(5))}}, empty: true},
		{name: "a = NULL", r: Range{Equal: []types.Value{types.Null()}}, empty: true},
		{name: "a = 1, b < NULL", r: Range{Equal: []types.Value{i(1)}, Upper: []Bound{after(types.Null())}}, empty: true},
		{name: "a > NULL", r: Range{Lower: []Bound{after(types.Null())}}, empty: true},
	} {
		start, end, empty, err := c.r.span(tbl)
		if err != nil {
			t.Fatalf("%s: span: %v", c.name, err)
		}
		if empty != c.empty || !c.empty && (!bytes.Equal(start, c.want[0]) || !bytes.Equal(end, c.want[1])) {
			t.Errorf("the keys of %s = [%x, %x), empty %v; want [%x, %x), empty %v", c.name, start, end, empty, c.want[0], c.want[1], c.empty)
		}
	}
	for name, r := range map[string]Range{
		"a STRING value of an INT64 column":            {Equal: []types.Value{s("1")}},
		"a bound of a STRING column of the wrong kind": {Equal: []types.Value{i(1)}, Lower: []Bound{after(i(2))}},
		"more values than the primary key has columns": {Equal: []types.Value{i(1), s("x")}, Lower: []Bound{after(i(2))}},
	} {
		if start, end, _, err := r.span(tbl); err == nil {
			t.Errorf("%s: span = [%x, %x), want an error", name, start, end)
		}
	}
}
