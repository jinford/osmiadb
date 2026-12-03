package bind

import (
	"errors"
	"maps"
	"math"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// keeper runs each subquery as oneScan does, and keeps what Keep builds for
// the statement, as the executor does. holds counts the bytes that the
// kept results hold.
type keeper struct {
	*oneScan
	kept  map[int]any
	holds int
}

func newKeeper(rows [][]types.Value) *keeper {
	return &keeper{oneScan: &oneScan{rows: rows, runs: map[int]int{}}, kept: map[int]any{}}
}

func (r *keeper) Keep(q *Subquery, build func(hold func(size int) error) (any, error)) (any, error) {
	if v, ok := r.kept[q.Index]; ok {
		return v, nil
	}
	v, err := build(func(size int) error { r.holds += size; return nil })
	if err == nil {
		r.kept[q.Index] = v
	}
	return v, err
}

// A subquery that reads no row outside itself, and is not Volatile, runs
// once in a run of the statement, also inside a subquery that runs for
// each row. A subquery that reads the row of the query around it, or is
// Volatile, runs again at each evaluation of its expression.
func TestAFixedSubqueryRunsOnceInARunOfItsStatement(t *testing.T) {
	registerForTest(t, function{name: "test_volatile", volatile: true, compile: func(*binder, *syntax.Call, *scope) (*Expr, error) {
		return constantOf(types.Int64Value(10), types.Of(types.Int64)), nil
	}})
	c := twoTables(t)
	i := types.Int64Value
	u := [][]types.Value{{i(1), i(10), types.ArrayValue(nil)}, {i(2), i(20), types.ArrayValue(nil)}}
	for _, q := range []struct {
		sql  string
		want []bool
		runs map[int]int
	}{
		{"SELECT id FROM t WHERE EXISTS (SELECT id FROM u WHERE ref = 10)", []bool{true, true, true}, map[int]int{0: 1}},
		{"SELECT id FROM t WHERE (SELECT id FROM u WHERE ref = 20) = 2", []bool{true, true, true}, map[int]int{0: 1}},
		{"SELECT id FROM t WHERE id - 9 IN (SELECT id FROM u)", []bool{true, false, false}, map[int]int{0: 1}},
		{"SELECT id FROM t WHERE EXISTS (SELECT id FROM u WHERE ref = t.id)", []bool{true, false, true}, map[int]int{0: 3}},
		{"SELECT id FROM t WHERE (SELECT id FROM u WHERE ref = t.id) = 2", []bool{false, false, true}, map[int]int{0: 3}},
		{"SELECT id FROM t WHERE 1 IN (SELECT id FROM u WHERE ref = t.id)", []bool{true, false, false}, map[int]int{0: 3}},
		{"SELECT id FROM t WHERE EXISTS (SELECT id FROM u WHERE ref = test_volatile())", []bool{true, true, true}, map[int]int{0: 3}},
		{"SELECT id FROM t WHERE EXISTS (SELECT id FROM u WHERE ref = t.id AND id IN (SELECT id FROM u AS w WHERE w.ref = 10))", []bool{true, false, false}, map[int]int{0: 3, 1: 1}},
	} {
		sel := selectIn(t, q.sql, c)
		runner := newKeeper(u)
		env := &Env{Work: unlimited{}, Queries: runner}
		var got []bool
		for _, id := range []int64{10, 15, 20} {
			v, err := sel.Where.Eval([]types.Value{i(id), types.StringValue("a")}, env)
			if err != nil {
				t.Fatalf("%s for the id %d: %v", q.sql, id, err)
			}
			got = append(got, !v.IsNull() && v.AsBool())
		}
		if !slices.Equal(got, q.want) || !maps.Equal(runner.runs, q.runs) {
			t.Errorf("%s = %v for the rows of t, and runs the subqueries %v times; want %v, and %v", q.sql, got, runner.runs, q.want, q.runs)
		}
	}
}

// listed runs each subquery as the rows rows, whatever its query, each with
// the size 10, and keeps what Keep builds, as keeper does.
type listed struct {
	rows  [][]types.Value
	kept  map[int]any
	holds int
}

func (r *listed) Run(_ *Subquery, _ []types.Value, _ *Env, fn func(row []types.Value, size int) (bool, error)) error {
	for _, row := range r.rows {
		if more, err := fn(row, 10); err != nil || !more {
			return err
		}
	}
	return nil
}

func (r *listed) Keep(q *Subquery, build func(hold func(size int) error) (any, error)) (any, error) {
	if v, ok := r.kept[q.Index]; ok {
		return v, nil
	}
	v, err := build(func(size int) error { r.holds += size; return nil })
	if err == nil {
		r.kept[q.Index] = v
	}
	return v, err
}

// inWith evaluates the item of the SELECT sql, which has one parameter of
// the type of x, with the value x, and with the rows rows for each
// subquery, in an Env whose account is w. It returns the value, and the
// runner.
func inWith(t *testing.T, sql string, x types.Value, rows [][]types.Value, w Work) (types.Value, *listed, error) {
	t.Helper()
	typ, err := types.TypeOf(x)
	if err != nil {
		t.Fatal(err)
	}
	c := twoTables(t)
	s, err := bindIn(t, sql, c, c, typ)
	if err != nil {
		t.Fatalf("bind %q: %v", sql, err)
	}
	runner := &listed{rows: rows, kept: map[int]any{}}
	v, err := s.(*Select).Items[0].Eval(nil, &Env{Params: []types.Value{x}, Work: w, Queries: runner})
	return v, runner, err
}

// The set of the values of IN holds each value once, and NULL once: the
// statement counts the size of the row of each in its working memory. IN
// finds a value by its hash, and compares it with the values that can make
// it UNKNOWN: the values that hold NULL, or every value when X holds NULL.
func TestTheSetOfINHoldsEachValueOnce(t *testing.T) {
	i, null := types.Int64Value, types.Null()
	ints := [][]types.Value{{i(1)}, {i(1)}, {null}, {i(2)}, {null}, {i(1)}, {i(3)}}
	for _, c := range []struct {
		x    types.Value
		want types.Value
	}{
		{i(2), types.BoolValue(true)},
		{i(5), null},
	} {
		v, runner, err := inWith(t, "SELECT ? IN (SELECT id FROM u) AS v", c.x, ints, unlimited{})
		if err != nil || !types.Equal(v, c.want) || runner.holds != 40 {
			t.Errorf("%v IN the set = %v, %v, and the set holds %d bytes; want %v, and 40", c.x, v, err, runner.holds, c.want)
		}
	}
	pair := func(a, b types.Value) types.Value { return types.StructValue([]types.Value{a, b}) }
	pairs := [][]types.Value{{pair(i(1), i(1))}, {pair(i(2), null)}, {pair(i(2), null)}, {pair(i(3), i(3))}}
	for _, c := range []struct {
		x    types.Value
		want types.Value
	}{
		{pair(i(1), i(1)), types.BoolValue(true)},
		{pair(i(2), i(2)), null},
		{pair(i(4), i(4)), types.BoolValue(false)},
		{pair(i(3), null), null},
		{pair(i(4), null), types.BoolValue(false)},
	} {
		v, runner, err := inWith(t, "SELECT ? IN (SELECT STRUCT(id AS a, ref AS b) FROM u) AS v", c.x, pairs, unlimited{})
		if err != nil || !types.Equal(v, c.want) || runner.holds != 30 {
			t.Errorf("%v IN the set = %v, %v, and the set holds %d bytes; want %v, and 30", c.x, v, err, runner.holds, c.want)
		}
	}
}

// IN counts each comparison of the lookup and of the build of its set in the
// account of the statement, and stops with the error of the account: values
// that have one hash, such as JSON values, make the loops long.
func TestINCountsEachComparisonOfItsSet(t *testing.T) {
	var docs [][]types.Value
	for n := range 100 {
		docs = append(docs, []types.Value{types.JSONValue("[" + string(rune('0'+n%10)) + "," + string(rune('0'+n/10)) + "]")})
	}
	const sql = "SELECT ? IN (SELECT CAST(t.name AS JSON) AS j FROM t) AS v"
	x := types.JSONValue("[]")
	counted := &stopAt{at: math.MaxInt}
	if v, _, err := inWith(t, sql, x, docs, counted); err != nil || v.IsNull() || v.AsBool() {
		t.Fatalf("the JSON value IN the set = %v, %v, want FALSE", v, err)
	}
	// The build compares each value with the values before it, and the
	// lookup compares X with each value.
	if want := 100*99/2 + 100; counted.passes < want {
		t.Errorf("IN passed the account %d times, want at least %d", counted.passes, want)
	}
	for _, at := range []int{1, counted.passes} {
		if _, _, err := inWith(t, sql, x, docs, &stopAt{at: at}); !errors.Is(err, errStopped) {
			t.Errorf("IN with an account that stops at the pass %d = %v, want its error", at, err)
		}
	}
}
