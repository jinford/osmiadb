package plan

import (
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// keyed returns the table with the object ID 7:
//
//	a INT64, b STRING, c INT64, d Nullable(INT64), e Array(STRING),
//	f INT64, PRIMARY KEY (a, b)
//
// with the unique constraints uq_c (c) and uq_a (a), and the indexes
// ix_cd (c DESC, d), ix_fc (f, c), d_by (d), d_aa (d), and ix_e (e, c).
func keyed(t *testing.T) *catalog.Table {
	t.Helper()
	tbl := catalog.NewTable(7)
	for _, c := range []catalog.Column{
		{Name: "a", Type: types.Of(types.Int64)},
		{Name: "b", Type: types.Of(types.String)},
		{Name: "c", Type: types.Of(types.Int64)},
		{Name: "d", Type: nullable(t, types.Of(types.Int64))},
		{Name: "e", Type: arrayOf(t, types.Of(types.String))},
		{Name: "f", Type: types.Of(types.Int64)},
	} {
		if _, err := tbl.AddColumn(c.Name, c.Type); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{1, 2}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct {
		name string
		cols []catalog.ColumnID
	}{{"uq_c", []catalog.ColumnID{3}}, {"uq_a", []catalog.ColumnID{1}}} {
		if _, err := tbl.AddUnique(u.name, u.cols); err != nil {
			t.Fatal(err)
		}
	}
	asc := func(id catalog.ColumnID) catalog.IndexColumn { return catalog.IndexColumn{ID: id} }
	for _, ix := range []struct {
		name string
		cols []catalog.IndexColumn
	}{
		{"ix_cd", []catalog.IndexColumn{{ID: 3, Descending: true}, asc(4)}},
		{"ix_fc", []catalog.IndexColumn{asc(6), asc(3)}},
		{"d_by", []catalog.IndexColumn{asc(4)}},
		{"d_aa", []catalog.IndexColumn{asc(4)}},
		{"ix_e", []catalog.IndexColumn{asc(5), asc(3)}},
	} {
		if _, err := tbl.AddIndex(ix.name, ix.cols); err != nil {
			t.Fatal(err)
		}
	}
	return tbl
}

func nullable(t *testing.T, typ types.Type) types.Type {
	t.Helper()
	n, err := types.NullableOf(typ)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func arrayOf(t *testing.T, typ types.Type) types.Type {
	t.Helper()
	a, err := types.ArrayOf(typ)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// A scan reads by the key whose ranges take the most columns, then by the
// key with the most columns with a condition of equality, then by the
// primary key, a unique constraint, and an index, in this order, and then
// by the key whose name is first in the order of its bytes. A key whose
// ranges take no column narrows nothing, so the scan then reads the whole
// table by the primary key. The Array column of a multi-valued index takes
// has, has_any on either side, and has_all, and no other condition.
// Neither the values of the parameters nor the order of the terms change
// the key.
func TestAScanReadsByTheKeyWhoseRangesTakeTheMostColumns(t *testing.T) {
	tbl := keyed(t)
	for _, c := range []struct {
		where string
		want  string
	}{
		{"TRUE", "TABLE public.t PRIMARY KEY ()"},
		{"b = 'x'", "TABLE public.t PRIMARY KEY ()"},
		{"a = 1", "TABLE public.t PRIMARY KEY (a)"},
		{"a = 1 AND b > 'x'", "TABLE public.t PRIMARY KEY (a, b)"},
		{"c = 1", "TABLE public.t UNIQUE uq_c (c)"},
		{"c > 1", "TABLE public.t UNIQUE uq_c (c)"},
		{"c = 1 AND d = 2", "TABLE public.t INDEX ix_cd (c, d)"},
		{"d = 2 AND c = ?", "TABLE public.t INDEX ix_cd (c, d)"},
		{"c = 1 AND d IS NULL", "TABLE public.t INDEX ix_cd (c, d)"},
		{"c = 1 AND d > 2 AND f = 1", "TABLE public.t INDEX ix_fc (f, c)"},
		{"a = 1 AND b > 'x' AND c = 1 AND d > 2", "TABLE public.t PRIMARY KEY (a, b)"},
		{"a = 1 AND b = 'x' AND f = 1 AND c = 1", "TABLE public.t PRIMARY KEY (a, b)"},
		{"d = 2", "TABLE public.t INDEX d_aa (d)"},
		{"d IS NULL", "TABLE public.t INDEX d_aa (d)"},
		{"d BETWEEN 1 AND 3", "TABLE public.t INDEX d_aa (d)"},
		{"has(e, 'x')", "TABLE public.t INDEX ix_e (e)"},
		{"has_any(e, ARRAY['x', 'y'])", "TABLE public.t INDEX ix_e (e)"},
		{"has_any(ARRAY['x', 'y'], e)", "TABLE public.t INDEX ix_e (e)"},
		{"has_all(e, ?)", "TABLE public.t INDEX ix_e (e)"},
		{"has(e, 'x') AND c = 1", "TABLE public.t INDEX ix_e (e, c)"},
		{"has(e, 'x') AND c > 1", "TABLE public.t INDEX ix_e (e, c)"},
		{"has_all(ARRAY['x'], e)", "TABLE public.t PRIMARY KEY ()"},
		{"e = ARRAY['x']", "TABLE public.t PRIMARY KEY ()"},
		{"has(e, b)", "TABLE public.t PRIMARY KEY ()"},
		{"NOT has(e, 'x')", "TABLE public.t PRIMARY KEY ()"},
		{"has(e, 'x') OR c = 1", "TABLE public.t PRIMARY KEY ()"},
	} {
		var params []types.Value
		switch c.where {
		case "d = 2 AND c = ?":
			params = []types.Value{types.Int64Value(1)}
		case "has_all(e, ?)":
			params = []types.Value{types.ArrayValue([]types.Value{types.StringValue("x")})}
		}
		p := planOf(t, tbl, "SELECT * FROM t WHERE "+c.where, params)
		if got := Reads(p); len(got) != 1 || got[0].String() != c.want {
			t.Errorf("the reads of WHERE %s = %v, want %s", c.where, got, c.want)
		}
	}
}

// The ranges of the Array column of a multi-valued index hold the first
// condition on its elements in the text: its form and its value. They hold
// no other condition on the column.
func TestTheRangesOfAnArrayTakeTheFirstConditionOnItsElements(t *testing.T) {
	tbl := keyed(t)
	for _, c := range []struct {
		where string
		form  bind.Form
		value types.Value
	}{
		{"has(e, 'x')", bind.FormHas, types.StringValue("x")},
		{"has(e, 'x') AND has(e, 'y')", bind.FormHas, types.StringValue("x")},
		{"has_all(e, ARRAY['y']) AND has(e, 'x')", bind.FormHasAll, types.ArrayValue([]types.Value{types.StringValue("y")})},
		{"length(e) = 1 AND has_any(ARRAY['z'], e)", bind.FormHasAny, types.ArrayValue([]types.Value{types.StringValue("z")})},
	} {
		p := planOf(t, tbl, "SELECT * FROM t WHERE "+c.where, nil)
		cols := Scans(p)[0].Range.Columns
		if len(cols) != 1 || cols[0].Elements == nil || len(cols[0].Equal)+len(cols[0].Lower)+len(cols[0].Upper) != 0 {
			t.Fatalf("the ranges of WHERE %s = %+v, want the condition on the elements of e alone", c.where, cols)
		}
		e := cols[0].Elements
		v, err := e.Value.Eval(nil, &bind.Env{Work: unlimited{}})
		if err != nil || e.Form != c.form || !types.Equal(v, c.value) {
			t.Errorf("the condition on the elements of WHERE %s has the form %d and the value %v, %v; want %d and %v", c.where, e.Form, v, err, c.form, c.value)
		}
	}
}

// A query leaves out its sort when the scan of its first table gives the
// rows in the order of ORDER BY: a scan by the primary key in the order of
// its columns, and a scan by another key in the order of the columns of the
// key, and then of the primary key. A column that a condition of the ranges
// fixes to one value orders no row, so ORDER BY can leave it out, or name
// it anywhere. An item in the other direction of the key, or with NULL on
// the other side of a column that allows NULL, needs the sort. A
// multi-valued index orders its rows by no column from its Array column on.
// A correlated subquery leaves out its sort as a query does.
func TestAQueryLeavesOutTheSortWhenItsScanGivesTheOrder(t *testing.T) {
	tbl := keyed(t)
	desc := catalog.NewTable(7)
	for _, c := range []catalog.Column{
		{Name: "a", Type: types.Of(types.Int64)},
		{Name: "g", Type: nullable(t, types.Of(types.Int64))},
		{Name: "h", Type: types.Of(types.Int64)},
	} {
		if _, err := desc.AddColumn(c.Name, c.Type); err != nil {
			t.Fatal(err)
		}
	}
	if err := desc.SetPrimaryKey("_pkey", []catalog.ColumnID{1}); err != nil {
		t.Fatal(err)
	}
	if _, err := desc.AddIndex("ix_gh", []catalog.IndexColumn{{ID: 2, Descending: true}, {ID: 3}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		tbl    *catalog.Table
		where  string
		order  string
		sorted bool
	}{
		{tbl, "TRUE", "a, b", false},
		{tbl, "TRUE", "b", true},
		{tbl, "a = 1", "a, b", false},
		{tbl, "a = 1", "b", false},
		{tbl, "a = 1", "b, a", false},
		{tbl, "a IN (1)", "b", false},
		{tbl, "a = 1", "b DESC", true},
		{tbl, "a IN (1, 2)", "b", true},
		{tbl, "a > 1", "b", true},
		{tbl, "c = 1", "a, b", false},
		{tbl, "c = 1", "b", true},
		{tbl, "c > 1", "a, b", true},
		{tbl, "c > 1", "c, a, b", false},
		{tbl, "d IS NULL", "a, b", false},
		{tbl, "f = 1 AND c > 2", "c, a", false},
		{tbl, "f = 1 AND c > 2", "c DESC", true},
		{tbl, "f = 1 AND c > 2", "a", true},
		{tbl, "c = 1 AND d > 2", "d, a, b", false},
		{tbl, "c = 1 AND d > 2", "d NULLS FIRST", true},
		{tbl, "c = 1 AND d > 2", "d DESC", true},
		{tbl, "has(e, 'x') AND c = 1", "c", false},
		{tbl, "has(e, 'x') AND c = 1", "a, b", true},
		{desc, "g > 1", "g DESC, h, a", false},
		{desc, "g > 1", "g DESC NULLS LAST", true},
		{desc, "g > 1", "g", true},
		{desc, "g > 1", "g DESC, a", true},
	} {
		sql := "SELECT * FROM t WHERE " + c.where + " ORDER BY " + c.order
		if got := sorts(planOf(t, c.tbl, sql, nil)); got != c.sorted {
			t.Errorf("the plan of %s sorts: %t, want %t", sql, got, c.sorted)
		}
	}
	for sql, sorted := range map[string]bool{
		"SELECT ARRAY(SELECT x.b FROM t AS x WHERE x.a = t.a ORDER BY x.b) AS bs FROM t":      false,
		"SELECT ARRAY(SELECT x.b FROM t AS x WHERE x.a = t.a ORDER BY x.b DESC) AS bs FROM t": true,
	} {
		if got := sorts(planOf(t, tbl, sql, nil)); got != sorted {
			t.Errorf("the plan of %s sorts: %t, want %t", sql, got, sorted)
		}
	}
}

// sorts reports whether a node of the plan p or of its subqueries is a
// Sort.
func sorts(p Plan) bool {
	found := false
	var walk func(n Node)
	walk = func(n Node) {
		if _, ok := n.(*Sort); ok {
			found = true
		}
		for _, in := range n.Inputs() {
			walk(in)
		}
	}
	walk(p.(*Select).Root)
	for _, n := range Subqueries(p) {
		walk(n)
	}
	return found
}

func TestPaginatedKeyOrderDetection(t *testing.T) {
	tbl := keyed(t)
	idxOnly := catalog.NewTable(8)
	for _, c := range []catalog.Column{
		{Name: "a", Type: types.Of(types.Int64)},
		{Name: "b", Type: types.Of(types.String)},
		{Name: "c", Type: types.Of(types.Int64)},
		{Name: "d", Type: nullable(t, types.Of(types.Int64))},
	} {
		if _, err := idxOnly.AddColumn(c.Name, c.Type); err != nil {
			t.Fatal(err)
		}
	}
	if err := idxOnly.SetPrimaryKey("_pkey", []catalog.ColumnID{1, 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := idxOnly.AddIndex("ix_cd", []catalog.IndexColumn{{ID: 3, Descending: true}, {ID: 4}}); err != nil {
		t.Fatal(err)
	}

	pagePlanOf := func(table *catalog.Table, sql string) *PagePlan {
		t.Helper()
		parsed, perr := syntax.Parse(sql)
		if perr != nil {
			t.Fatalf("parse %q: %v", sql, perr)
		}
		c := oneTable{t: table}
		bound, err := bind.Bind(parsed, bind.Catalog{Uses: c, Reads: c}, bind.Request{Paginated: true})
		if err != nil {
			t.Fatalf("bind %q: %v", sql, err)
		}
		sel := Build(bound).(*Select)
		if sel.Page == nil {
			t.Fatalf("plan %q has nil Page", sql)
		}
		return sel.Page
	}
	for _, c := range []struct {
		tbl  *catalog.Table
		sql  string
		want KeyOrder
	}{
		{tbl, "SELECT a FROM t ORDER BY a, b", ForwardKeyOrder},
		{tbl, "SELECT a FROM t ORDER BY a DESC, b DESC", ReverseKeyOrder},
		{tbl, "SELECT a FROM t ORDER BY a DESC", ReverseKeyOrder}, // PK auto-completes b DESC
		{tbl, "SELECT a FROM t ORDER BY a ASC, b DESC", NoKeyOrder},
		{tbl, "SELECT a FROM t WHERE a = 1 ORDER BY b", ForwardKeyOrder},
		{tbl, "SELECT a FROM t WHERE a = 1 ORDER BY b DESC", ReverseKeyOrder},
		// Unique key uq_c(c) with PK (a, b) auto-completed.
		{tbl, "SELECT a FROM t WHERE c > 1 ORDER BY c", ForwardKeyOrder},
		{tbl, "SELECT a FROM t WHERE c > 1 ORDER BY c DESC", ReverseKeyOrder},
		// Unique key uq_a(a) where PK (a, b) shares column a (non-duplicate completion).
		{tbl, "SELECT a FROM t WHERE a > 1 ORDER BY a", ForwardKeyOrder},
		{tbl, "SELECT a FROM t WHERE a > 1 ORDER BY a DESC", ReverseKeyOrder},
		// Index ix_cd(c DESC, d ASC) with PK (a, b) ASC.
		{idxOnly, "SELECT a FROM t WHERE c > 1 ORDER BY c DESC, d ASC", ForwardKeyOrder},
		{idxOnly, "SELECT a FROM t WHERE c > 1 ORDER BY c ASC, d DESC", ReverseKeyOrder},
		{idxOnly, "SELECT a FROM t WHERE c > 1 ORDER BY c DESC, d DESC", NoKeyOrder},
		{tbl, "SELECT a FROM t WHERE c = 1 AND d > 2 ORDER BY d", ForwardKeyOrder},
		{tbl, "SELECT a FROM t WHERE c = 1 AND d > 2 ORDER BY d DESC", ReverseKeyOrder},
		{tbl, "SELECT a FROM t WHERE c = 1 AND d > 2 ORDER BY d NULLS FIRST", NoKeyOrder},
		// Multi-valued Array index ix_e(e, c) always remains NoKeyOrder.
		{tbl, "SELECT a FROM t WHERE has(e, 'x') AND c = 1 ORDER BY c", NoKeyOrder},
	} {
		pp := pagePlanOf(c.tbl, c.sql)
		if pp.KeyOrder != c.want {
			t.Errorf("KeyOrder(%q) = %v, want %v", c.sql, pp.KeyOrder, c.want)
		}
	}
}
