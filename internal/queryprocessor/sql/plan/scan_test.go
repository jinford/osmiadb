package plan

import (
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// pairs returns the table with the object ID 7:
//
//	a INT64, b STRING, c INT64, PRIMARY KEY (a, b)
func pairs(t *testing.T) *catalog.Table {
	t.Helper()
	tbl := catalog.NewTable(7)
	for _, c := range []catalog.Column{{Name: "a", Type: types.Of(types.Int64)}, {Name: "b", Type: types.Of(types.String)}, {Name: "c", Type: types.Of(types.Int64)}} {
		if _, err := tbl.AddColumn(c.Name, c.Type); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{1, 2}); err != nil {
		t.Fatal(err)
	}
	return tbl
}

// oneTable is a catalog with the namespace public and its table t alone.
type oneTable struct{ t *catalog.Table }

func (c oneTable) Name(ns catalog.ObjectID, name string) (catalog.NameTarget, bool, error) {
	switch {
	case ns == catalog.NoNamespace && name == catalog.PublicName:
		return catalog.NameTarget{Kind: catalog.KindNamespace, ID: catalog.PublicID}, true, nil
	case ns == catalog.PublicID && name == "t":
		return c.t.Object(), true, nil
	}
	return catalog.NameTarget{}, false, nil
}

func (c oneTable) Descriptor(id catalog.ObjectID) (catalog.Descriptor, bool, error) {
	if id == c.t.ID {
		return c.t, true, nil
	}
	return nil, false, nil
}

// planOf returns the plan of the statement sql on the table public.t, with
// the kinds of the values params.
func planOf(t *testing.T, tbl *catalog.Table, sql string, params []types.Value) Plan {
	t.Helper()
	return Build(boundOf(t, tbl, sql, params))
}

// boundOf returns the statement sql on the table public.t after bind, with
// the kinds of the values params.
func boundOf(t *testing.T, tbl *catalog.Table, sql string, params []types.Value) bind.Statement {
	t.Helper()
	p, perr := syntax.Parse(sql)
	if perr != nil {
		t.Fatalf("parse %q: %v", sql, perr)
	}
	typs := make([]types.Type, len(params))
	for i, v := range params {
		var err error
		if typs[i], err = types.TypeOf(v); err != nil {
			t.Fatalf("the type of the parameter %d: %v", i+1, err)
		}
	}
	c := oneTable{t: tbl}
	s, err := bind.Bind(p, bind.Catalog{Uses: c, Reads: c}, bind.Request{Params: typs})
	if err != nil {
		t.Fatalf("bind %q: %v", sql, err)
	}
	return s
}

// unlimited is the account of the evaluations of the tests, which never
// stops them.
type unlimited struct{}

func (unlimited) Pass(int) error { return nil }

// bound is a bound of a range with its value.
type bound struct {
	value     types.Value
	inclusive bool
}

// sameBound reports whether a and b are the same bound.
func sameBound(a, b bound) bool { return a.inclusive == b.inclusive && types.Equal(a.value, b.value) }

// rangeValues returns the values of the range r with the values params of
// the parameters.
func rangeValues(t *testing.T, r Range, params []types.Value) (equal []types.Value, lower, upper []bound) {
	t.Helper()
	eval := func(x *bind.Expr) types.Value {
		v, err := x.Eval(nil, &bind.Env{Params: params, Work: unlimited{}})
		if err != nil {
			t.Fatalf("evaluate an end of the range: %v", err)
		}
		return v
	}
	for _, x := range r.Equal {
		equal = append(equal, eval(x))
	}
	for _, b := range r.Lower {
		lower = append(lower, bound{eval(b.Value), b.Inclusive})
	}
	for _, b := range r.Upper {
		upper = append(upper, bound{eval(b.Value), b.Inclusive})
	}
	return equal, lower, upper
}

// The range of the primary key that a statement reads takes the conditions
// of '=' on the first columns of the key, and then the conditions of '<',
// '<=', '>', '>=', and BETWEEN on the next column, from the outermost chain
// of AND.
// Another condition does not narrow the range. The columns of the range are
// the range_columns of EXPLAIN.
func TestTheRangeOfAScanFollowsTheConditionsOnThePrimaryKey(t *testing.T) {
	tbl := pairs(t)
	i, s := types.Int64Value, types.StringValue
	after := func(v types.Value) bound { return bound{value: v} }
	from := func(v types.Value) bound { return bound{value: v, inclusive: true} }
	for _, c := range []struct {
		where        string
		params       []types.Value
		equal        []types.Value
		lower, upper []bound
		columns      []string
	}{
		{where: "TRUE"},
		{where: "a = 1", equal: []types.Value{i(1)}, columns: []string{"a"}},
		{where: "1 = a", equal: []types.Value{i(1)}, columns: []string{"a"}},
		{where: "a = 1 AND b = 'x'", equal: []types.Value{i(1), s("x")}, columns: []string{"a", "b"}},
		{where: "b = 'x' AND a = 1 AND c = 3", equal: []types.Value{i(1), s("x")}, columns: []string{"a", "b"}},
		{where: "a = 1 AND b > 'x'", equal: []types.Value{i(1)}, lower: []bound{after(s("x"))}, columns: []string{"a", "b"}},
		{where: "a = 1 AND b >= 'x' AND b < 'z'", equal: []types.Value{i(1)}, lower: []bound{from(s("x"))}, upper: []bound{after(s("z"))}, columns: []string{"a", "b"}},
		{where: "a > 1 AND a <= 5", lower: []bound{after(i(1))}, upper: []bound{from(i(5))}, columns: []string{"a"}},
		{where: "5 >= a AND 1 < a", lower: []bound{after(i(1))}, upper: []bound{from(i(5))}, columns: []string{"a"}},
		{where: "a > 1 AND a > ?", params: []types.Value{i(3)}, lower: []bound{after(i(1)), after(i(3))}, columns: []string{"a"}},
		{where: "a > 1 AND b = 'x'", lower: []bound{after(i(1))}, columns: []string{"a"}},
		{where: "a = 1 AND a = 2", equal: []types.Value{i(1)}, columns: []string{"a"}},
		{where: "a > 5 AND a < 3", lower: []bound{after(i(5))}, upper: []bound{after(i(3))}, columns: []string{"a"}},
		{where: "a = ?", params: []types.Value{types.Null()}, equal: []types.Value{types.Null()}, columns: []string{"a"}},
		{where: "a = 1 AND b < ?", params: []types.Value{types.Null()}, equal: []types.Value{i(1)}, upper: []bound{after(types.Null())}, columns: []string{"a", "b"}},
		{where: "a BETWEEN 1 AND 5", lower: []bound{from(i(1))}, upper: []bound{from(i(5))}, columns: []string{"a"}},
		{where: "a = 1 AND b BETWEEN 'x' AND ?", params: []types.Value{s("z")}, equal: []types.Value{i(1)}, lower: []bound{from(s("x"))}, upper: []bound{from(s("z"))}, columns: []string{"a", "b"}},
		{where: "a BETWEEN 1 AND 5 AND a > 2", lower: []bound{from(i(1)), after(i(2))}, upper: []bound{from(i(5))}, columns: []string{"a"}},
		{where: "a NOT BETWEEN 1 AND 5"},
		{where: "1 BETWEEN a AND 5"},
		{where: "a BETWEEN c AND 5"},
		{where: "b = 'x'"},
		{where: "a = 1 OR a = 2"},
		{where: "a = c"},
		{where: "c = 1"},
		{where: "a + 0 = 1"},
		{where: "NOT a = 1"},
		{where: "a != 1"},
	} {
		p := planOf(t, tbl, "SELECT * FROM t WHERE "+c.where, c.params)
		scans := Scans(p)
		if _, ok := p.(*Select); !ok || len(scans) != 1 {
			t.Fatalf("the plan of %q is %#v, want a SELECT with a scan", c.where, p)
		}
		equal, lower, upper := rangeValues(t, scans[0].Range, c.params)
		if !slices.EqualFunc(equal, c.equal, types.Equal) || !slices.EqualFunc(lower, c.lower, sameBound) || !slices.EqualFunc(upper, c.upper, sameBound) {
			t.Errorf("the range of %q = %v, lower %v, upper %v; want %v, lower %v, upper %v", c.where, equal, lower, upper, c.equal, c.lower, c.upper)
		}
		reads := Reads(p)
		if len(reads) != 1 || !slices.Equal(reads[0].RangeColumns, c.columns) {
			t.Errorf("the reads of %q = %v, want one read with the range columns %v", c.where, reads, c.columns)
		}
	}
}

// A comparison with a Volatile expression, such as a call of uuidv7(),
// narrows no range: the expression has a value for each row, and none for
// the whole statement. The other terms of AND narrow the range as before.
func TestAVolatileExpressionNarrowsNoRange(t *testing.T) {
	tbl := pairs(t)
	for _, c := range []struct {
		where string
		// operand returns the operand of WHERE that is Volatile.
		operand func(where *bind.Expr) *bind.Expr
		columns []string
	}{
		{"a = 1", func(w *bind.Expr) *bind.Expr { return w.Args[1] }, nil},
		{"1 = a", func(w *bind.Expr) *bind.Expr { return w.Args[0] }, nil},
		{"a = 1 AND b = 'x'", func(w *bind.Expr) *bind.Expr { return w.Args[1].Args[1] }, []string{"a"}},
		{"a = 1 AND b = 'x'", func(w *bind.Expr) *bind.Expr { return w.Args[0].Args[1] }, nil},
		{"a > 1 AND a < 5", func(w *bind.Expr) *bind.Expr { return w.Args[0].Args[1] }, []string{"a"}},
	} {
		sel := boundOf(t, tbl, "SELECT * FROM t WHERE "+c.where, nil).(*bind.Select)
		c.operand(sel.Where).Volatile = true
		p := Build(sel).(*Select)
		r := Scans(p)[0].Range
		for _, x := range slices.Concat(r.Equal, boundValues(r.Lower), boundValues(r.Upper)) {
			if x.Volatile {
				t.Errorf("the range of %q has a Volatile value", c.where)
			}
		}
		if reads := Reads(p); len(reads) != 1 || !slices.Equal(reads[0].RangeColumns, c.columns) {
			t.Errorf("the reads of %q with a Volatile operand = %v, want one read with the range columns %v", c.where, reads, c.columns)
		}
	}
}

// boundValues returns the values of the bounds bs.
func boundValues(bs []Bound) []*bind.Expr {
	out := make([]*bind.Expr, len(bs))
	for i, b := range bs {
		out[i] = b.Value
	}
	return out
}

// The plan holds no value of a parameter: the same statement with other
// values of the same kinds has the same range, and the executor evaluates
// its ends with the values.
func TestAPlanHoldsNoValueOfAParameter(t *testing.T) {
	tbl := pairs(t)
	const sql = "UPDATE t SET c = ? WHERE a = ? AND b >= ?"
	first := []types.Value{types.Int64Value(1), types.Int64Value(2), types.StringValue("x")}
	second := []types.Value{types.Int64Value(9), types.Int64Value(8), types.StringValue("y")}
	p := planOf(t, tbl, sql, first)
	u, ok := p.(*Update)
	if !ok {
		t.Fatalf("the plan of %q is %#v, want an UPDATE", sql, p)
	}
	for _, params := range [][]types.Value{first, second} {
		equal, lower, _ := rangeValues(t, u.Scan.Range, params)
		if !slices.EqualFunc(equal, params[1:2], types.Equal) || len(lower) != 1 || !sameBound(lower[0], bound{params[2], true}) {
			t.Errorf("the range of the plan with %v = %v, lower %v; want the values of the parameters", params, equal, lower)
		}
		if v, err := u.Values[0].Eval(nil, &bind.Env{Params: params, Work: unlimited{}}); err != nil || !types.Equal(v, params[0]) {
			t.Errorf("the value of SET with %v = %v, %v, want %v", params, v, err, params[0])
		}
	}
	if got := Reads(planOf(t, tbl, sql, second)); len(got) != 1 || got[0].String() != Reads(p)[0].String() {
		t.Errorf("the reads with other values = %v, want %v", got, Reads(p))
	}
}

// EXPLAIN shows a read for each scan of a table: none for INSERT and for a
// SELECT without FROM.
func TestTheReadsOfAPlanAreItsScans(t *testing.T) {
	tbl := pairs(t)
	for sql, want := range map[string][]string{
		"SELECT 1":                              nil,
		"SELECT * FROM t":                       {"TABLE public.t PRIMARY KEY ()"},
		"SELECT * FROM public.t WHERE a = 1":    {"TABLE public.t PRIMARY KEY (a)"},
		"DELETE FROM t WHERE a = 1 AND b < 'x'": {"TABLE public.t PRIMARY KEY (a, b)"},
		"UPDATE t SET c = 1":                    {"TABLE public.t PRIMARY KEY ()"},
		"INSERT INTO t VALUES (1, 'x', 2)":      nil,
	} {
		var got []string
		for _, r := range Reads(planOf(t, tbl, sql, nil)) {
			got = append(got, r.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("the reads of %q = %q, want %q", sql, got, want)
		}
	}
}
