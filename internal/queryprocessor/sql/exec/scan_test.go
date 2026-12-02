package exec

import (
	"bytes"
	"testing"

	"github.com/osmiadb/osmia/internal/keyspace/keyenc"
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
	prefix := func(vs ...types.Value) []byte {
		k, err := tbl.RowPrefix(vs)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	end := keyenc.PrefixEnd
	i, s := types.Int64Value, types.StringValue
	all := [2][]byte{prefix(), end(prefix())}
	for _, c := range []struct {
		where  string
		params []types.Value
		want   [2][]byte
		empty  bool
	}{
		{where: "TRUE", want: all},
		{where: "a = 1", want: [2][]byte{prefix(i(1)), end(prefix(i(1)))}},
		{where: "1 = a", want: [2][]byte{prefix(i(1)), end(prefix(i(1)))}},
		{where: "a = 1 AND b = 'x'", want: [2][]byte{prefix(i(1), s("x")), end(prefix(i(1), s("x")))}},
		{where: "b = 'x' AND a = 1 AND c = 3", want: [2][]byte{prefix(i(1), s("x")), end(prefix(i(1), s("x")))}},
		{where: "a = 1 AND b > 'x'", want: [2][]byte{end(prefix(i(1), s("x"))), end(prefix(i(1)))}},
		{where: "a = 1 AND b >= 'x' AND b < 'z'", want: [2][]byte{prefix(i(1), s("x")), prefix(i(1), s("z"))}},
		{where: "a > 1 AND a <= 5", want: [2][]byte{end(prefix(i(1))), end(prefix(i(5)))}},
		{where: "5 >= a AND 1 < a", want: [2][]byte{end(prefix(i(1))), end(prefix(i(5)))}},
		{where: "a > 1 AND a > ?", params: []types.Value{i(3)}, want: [2][]byte{end(prefix(i(3))), all[1]}},
		{where: "a > 1 AND b = 'x'", want: [2][]byte{end(prefix(i(1))), all[1]}},
		{where: "a = 1 AND a = 2", want: [2][]byte{prefix(i(1)), end(prefix(i(1)))}},
		{where: "b = 'x'", want: all},
		{where: "a = 1 OR a = 2", want: all},
		{where: "a = c", want: all},
		{where: "c = 1", want: all},
		{where: "a + 0 = 1", want: all},
		{where: "NOT a = 1", want: all},
		{where: "a != 1", want: all},
		{where: "a = ?", params: []types.Value{types.Null()}, empty: true},
		{where: "a = 1 AND b < ?", params: []types.Value{types.Null()}, empty: true},
		{where: "a > 5 AND a < 3", empty: true},
	} {
		p, perr := syntax.Parse("SELECT * FROM t WHERE " + c.where)
		if perr != nil {
			t.Fatalf("parse %q: %v", c.where, perr)
		}
		where := p.Statement.(*syntax.Query).Selects[0].Where
		r := &run{params: c.params}
		kr, err := r.chooseRange(where, &scope{table: tbl, name: "public.t", short: "t", qualifiers: [][]string{{"t"}}})
		if err != nil {
			t.Fatalf("chooseRange(%q): %v", c.where, err)
		}
		start, stop, empty, err := kr.span()
		if err != nil {
			t.Fatalf("span of %q: %v", c.where, err)
		}
		if empty != c.empty || !c.empty && (!bytes.Equal(start, c.want[0]) || !bytes.Equal(stop, c.want[1])) {
			t.Errorf("the range of %q = [%x, %x), empty %v; want [%x, %x), empty %v", c.where, start, stop, empty, c.want[0], c.want[1], c.empty)
		}
	}
}
