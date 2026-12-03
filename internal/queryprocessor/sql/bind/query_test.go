package bind

import (
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// tables is a catalog with the namespace public and the tables of byName.
type tables map[string]*catalog.Table

func (c tables) Name(ns catalog.ObjectID, name string) (catalog.NameTarget, bool, error) {
	if ns == catalog.NoNamespace && name == catalog.PublicName {
		return catalog.NameTarget{Kind: catalog.KindNamespace, ID: catalog.PublicID}, true, nil
	}
	if t, ok := c[name]; ok && ns == catalog.PublicID {
		return t.Object(), true, nil
	}
	return catalog.NameTarget{}, false, nil
}

func (c tables) Descriptor(id catalog.ObjectID) (catalog.Descriptor, bool, error) {
	for _, t := range c {
		if t.ID == id {
			return t, true, nil
		}
	}
	return nil, false, nil
}

// twoTables returns a catalog with the tables t and u:
//
//	t: id INT64, name STRING, PRIMARY KEY (id)
//	u: id INT64, ref INT64, tags Array(STRING), PRIMARY KEY (id)
func twoTables(t *testing.T) tables {
	t.Helper()
	tags, err := types.ArrayOf(types.Of(types.String))
	if err != nil {
		t.Fatal(err)
	}
	u := catalog.NewTable(8)
	for _, c := range []catalog.Column{{Name: "id", Type: types.Of(types.Int64)}, {Name: "ref", Type: types.Of(types.Int64)}, {Name: "tags", Type: tags}} {
		if _, err := u.AddColumn(c.Name, c.Type); err != nil {
			t.Fatal(err)
		}
	}
	if err := u.SetPrimaryKey("_pkey", []catalog.ColumnID{1}); err != nil {
		t.Fatal(err)
	}
	return tables{"t": items(t), "u": u}
}

// selectIn returns the SELECT sql after bind in the catalog c.
func selectIn(t *testing.T, sql string, c catalog.Reader) *Select {
	t.Helper()
	s, err := bindIn(t, sql, c, c)
	if err != nil {
		t.Fatalf("bind %q: %v", sql, err)
	}
	return s.(*Select)
}

// The row of a query holds the columns of the items of its FROM, in the
// order of the items. An expression reads the slots of that row, and its
// Deps count the items up to the last that it reads: ON reads the items up
// to its own.
func TestTheRowOfAQueryHoldsTheColumnsOfTheItemsOfFromInTheirOrder(t *testing.T) {
	c := twoTables(t)
	sel := selectIn(t, "SELECT u.ref, t.name, 1 + 1 AS two, u.id + t.id AS both FROM t JOIN u ON u.ref = t.id WHERE t.name = 'a'", c)
	if len(sel.From) != 2 || sel.From[1].Join != syntax.JoinInner || len(sel.From[0].Columns) != 2 || len(sel.From[1].Columns) != 3 {
		t.Fatalf("FROM binds to %+v, want the table t and then the INNER JOIN of u", sel.From)
	}
	if sel.From[0].At >= sel.From[1].At {
		t.Errorf("the items are at the offsets %d and %d, want the order of the statement", sel.From[0].At, sel.From[1].At)
	}
	for i, want := range []struct {
		slot int
		deps Deps
	}{
		{3, Deps{Items: 2}},
		{1, Deps{Items: 1}},
		{-1, Deps{}},
		{-1, Deps{Items: 2}},
	} {
		if x := sel.Items[i]; x.Slot != want.slot || x.Deps != want.deps {
			t.Errorf("the item %d reads the slot %d with %+v, want the slot %d with %+v", i, x.Slot, x.Deps, want.slot, want.deps)
		}
	}
	if on := sel.From[1].On; on.Deps != (Deps{Items: 2}) || on.Args[0].Slot != 3 || on.Args[1].Slot != 0 {
		t.Errorf("ON reads %+v, the slots %d and %d; want the two items, the slots 3 and 0", on.Deps, on.Args[0].Slot, on.Args[1].Slot)
	}
	if sel.Where.Deps != (Deps{Items: 1}) {
		t.Errorf("WHERE reads %+v, want the first item alone", sel.Where.Deps)
	}
	row := []types.Value{types.Int64Value(4), types.StringValue("a"), types.Int64Value(30), types.Int64Value(4), types.ArrayValue(nil)}
	want := []types.Value{types.Int64Value(4), types.StringValue("a"), types.Int64Value(2), types.Int64Value(34)}
	for i, x := range sel.Items {
		if v, err := x.Eval(row, &Env{Work: unlimited{}}); err != nil || !types.Equal(v, want[i]) {
			t.Errorf("the item %d = %v, %v; want %v", i, v, err, want[i])
		}
	}
	// ON takes a row that ends after its item, and WHERE of the first item
	// a row of that item alone.
	if v, err := sel.From[1].On.Eval(row, &Env{Work: unlimited{}}); err != nil || !v.AsBool() {
		t.Errorf("ON = %v, %v; want TRUE", v, err)
	}
	if v, err := sel.Where.Eval(row[:2], &Env{Work: unlimited{}}); err != nil || !v.AsBool() {
		t.Errorf("WHERE on the row of the first item = %v, %v; want TRUE", v, err)
	}
}

// '*' gives the columns of every item of FROM in their order, and <name>.*
// the columns of one. A column of the right item of a LEFT JOIN has the
// type of a value that can have nothing after its ON: Nullable, or the
// type itself for an Array, which has no NULL. Its ON reads the column
// with the type of the table.
func TestTheColumnsOfAJoinHaveTheTypesOfTheRowsOfTheQuery(t *testing.T) {
	c := twoTables(t)
	names := func(cols []Column) []string {
		out := make([]string, len(cols))
		for i, c := range cols {
			out[i] = c.Name + " " + c.Type.String()
		}
		return out
	}
	for _, q := range []struct {
		sql  string
		want []string
	}{
		{"SELECT * FROM t JOIN u ON TRUE", []string{"id INT64", "name STRING", "id INT64", "ref INT64", "tags Array(STRING)"}},
		{"SELECT * FROM t LEFT JOIN u ON u.ref = t.id", []string{"id INT64", "name STRING", "id Nullable(INT64)", "ref Nullable(INT64)", "tags Array(STRING)"}},
		{"SELECT u.*, t.name FROM t LEFT JOIN u ON u.ref = t.id", []string{"id Nullable(INT64)", "ref Nullable(INT64)", "tags Array(STRING)", "name STRING"}},
		{"SELECT b.*, a.id FROM u AS a LEFT JOIN t AS b ON TRUE CROSS JOIN t AS c", []string{"id Nullable(INT64)", "name Nullable(STRING)", "id INT64"}},
		{"SELECT public.t.*, ref + 1 FROM t CROSS JOIN public.u", []string{"id INT64", "name STRING", " INT64"}},
		{"SELECT u.ref + 1 FROM t LEFT JOIN u ON TRUE", []string{" Nullable(INT64)"}},
	} {
		if got := names(selectIn(t, q.sql, c).Columns); !slices.Equal(got, q.want) {
			t.Errorf("%s has the columns %q, want %q", q.sql, got, q.want)
		}
	}
	on := selectIn(t, "SELECT 1 AS one FROM t LEFT JOIN u ON u.ref = t.id", c).From[1].On
	if got := on.Args[0].typ.String(); got != "INT64" {
		t.Errorf("ON of the LEFT JOIN reads u.ref with the type %s, want INT64", got)
	}
}

// A name alone that is a column of two items of FROM, and two items of
// FROM that one name alone refers to, fail with INVALID_REQUEST: bind does
// not choose one. A name in front of a column names an item by the name
// that AS gives, and then not by the name of its table. ON reads the items
// up to its own, and a name of a later item is not there.
func TestANameThatDoesNotNameOneColumnOfFromFails(t *testing.T) {
	c := twoTables(t)
	for _, q := range []struct {
		sql  string
		want reasons.Error
	}{
		{"SELECT id FROM t JOIN u ON TRUE", reasons.InvalidRequest},
		{"SELECT t.id FROM t JOIN u ON id = 1", reasons.InvalidRequest},
		{"SELECT a.id FROM t AS a JOIN t AS b ON TRUE JOIN u ON TRUE WHERE name = 'x'", reasons.InvalidRequest},
		{"SELECT 1 AS one FROM t JOIN t ON TRUE", reasons.InvalidRequest},
		{"SELECT 1 AS one FROM t AS a CROSS JOIN u AS a", reasons.InvalidRequest},
		{"SELECT 1 AS one FROM t CROSS JOIN public.t", reasons.InvalidRequest},
		{"SELECT 1 AS one FROM t CROSS JOIN u AS t", reasons.InvalidRequest},
		{"SELECT t.id FROM t AS a JOIN u ON TRUE", reasons.ObjectNotFound},
		{"SELECT x.* FROM t AS a JOIN u ON TRUE", reasons.ObjectNotFound},
		{"SELECT t.* FROM t AS a JOIN u ON TRUE", reasons.ObjectNotFound},
		{"SELECT a.id FROM t AS a JOIN u ON u.ref = b.id JOIN t AS b ON TRUE", reasons.ObjectNotFound},
		{"SELECT a.id FROM t AS a JOIN u ON nothing = 1", reasons.ObjectNotFound},
		{"SELECT a.nothing FROM t AS a JOIN u ON TRUE", reasons.ObjectNotFound},
		{"SELECT a.id FROM t AS a JOIN u ON u.ref", reasons.TypeMismatch},
		{"SELECT * FROM t JOIN u ON TRUE ORDER BY tags", reasons.TypeMismatch},
		{"SELECT ref, t.name, t.id, public.u.id, a.id FROM t JOIN u ON TRUE CROSS JOIN t AS a", reasons.Error{}},
		{"SELECT a.id FROM t AS a JOIN t AS b ON a.id = b.id ORDER BY b.name", reasons.Error{}},
	} {
		_, err := bindIn(t, q.sql, c, c)
		if got := reasonOf(err); got != q.want || (err == nil) != (q.want == reasons.Error{}) {
			t.Errorf("bind of %q: %v, want the reason %v", q.sql, err, q.want)
		}
	}
}

// existsForTest registers the function test_exists for the test t. Its
// argument is a subquery, and it is TRUE when the subquery has a row: it
// binds the subquery, and runs it through the Env, as each expression of a
// subquery does.
func existsForTest(t *testing.T) {
	t.Helper()
	registerForTest(t, function{name: "test_exists", compile: func(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
		q, err := b.subquery(e.Args[0].(*syntax.Subquery).Query, sc)
		if err != nil {
			return nil, err
		}
		return q.expr(types.Of(types.Bool), func(row []types.Value, env *Env) (types.Value, error) {
			found := false
			err := env.Queries.Run(q, row, env, func([]types.Value, int) (bool, error) {
				found = true
				return false, nil
			})
			return types.BoolValue(found), err
		}), nil
	}})
}

// oneScan runs each subquery as a scan of rows, the rows of the one item of
// its FROM, with its WHERE. runs counts the runs of each subquery by its
// Index.
type oneScan struct {
	rows [][]types.Value
	runs map[int]int
}

func (r *oneScan) Run(q *Subquery, row []types.Value, env *Env, fn func(row []types.Value, size int) (bool, error)) error {
	r.runs[q.Index]++
	inner := *env
	inner.Outer = &Frame{Row: row, Outer: env.Outer}
	for _, in := range r.rows {
		if q.Query.Where != nil {
			v, err := q.Query.Where.Eval(in, &inner)
			if err != nil {
				return err
			}
			if v.IsNull() || !v.AsBool() {
				continue
			}
		}
		if more, err := fn(in, 0); err != nil || !more {
			return err
		}
	}
	return nil
}

// Keep builds the result at each call: oneScan keeps nothing.
func (r *oneScan) Keep(_ *Subquery, build func(hold func(size int) error) (any, error)) (any, error) {
	return build(func(int) error { return nil })
}

// A subquery reads the row of the query level that encloses it by the
// names of that level, after the names of its own FROM, and the rows of
// the levels further out. Its expression reads what the subquery reads
// from outside: the Deps of the subquery count the items of the level of
// the expression, and say whether a level further out is read. The
// statement holds its subqueries, each before the subqueries inside it.
func TestASubqueryReadsTheRowsOfTheLevelsThatEncloseIt(t *testing.T) {
	existsForTest(t)
	c := twoTables(t)
	for _, q := range []struct {
		sql string
		// deps are the Deps of each subquery, by its Index, and where the
		// Deps of WHERE.
		deps  []Deps
		where Deps
	}{
		{"SELECT t.id FROM t JOIN u ON TRUE WHERE test_exists((SELECT 1 AS one FROM u AS v WHERE v.ref = 7))", []Deps{{}}, Deps{}},
		{"SELECT t.id FROM t JOIN u ON TRUE WHERE test_exists((SELECT 1 AS one FROM u AS v WHERE v.ref = t.id))", []Deps{{Items: 1}}, Deps{Items: 1}},
		{"SELECT t.id FROM t JOIN u ON TRUE WHERE test_exists((SELECT 1 AS one FROM u AS v WHERE v.ref = u.ref AND v.id = t.id))", []Deps{{Items: 2}}, Deps{Items: 2}},
		// The name id is a column of the level of the subquery, so the
		// subquery reads no level that encloses it.
		{"SELECT name FROM t WHERE test_exists((SELECT 1 AS one FROM u WHERE id = 7))", []Deps{{}}, Deps{}},
		{"SELECT id FROM t WHERE test_exists((SELECT 1 AS one FROM u WHERE ref = name))", nil, Deps{}},
		{"SELECT id FROM t WHERE test_exists((SELECT 1 AS one FROM u WHERE test_exists((SELECT 1 AS one FROM u AS w WHERE w.ref = t.id AND w.id = u.id))))", []Deps{{Items: 1}, {Items: 1, Outer: true}}, Deps{Items: 1}},
		{"SELECT id FROM t WHERE id = 1 AND test_exists((SELECT 1 AS one FROM u WHERE test_exists((SELECT 1 AS one FROM u AS w WHERE w.id = u.id))))", []Deps{{}, {Items: 1}}, Deps{Items: 1}},
	} {
		s, err := bindIn(t, q.sql, c, c)
		if q.deps == nil {
			if reasonOf(err) != reasons.TypeMismatch {
				t.Errorf("bind of %q: %v, want TYPE_MISMATCH: the subquery reads the STRING of the level that encloses it", q.sql, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("bind of %q: %v", q.sql, err)
			continue
		}
		sel := s.(*Select)
		var got []Deps
		for i, sq := range sel.Subqueries {
			if sq.Index != i {
				t.Errorf("%s: the subquery %d has the Index %d", q.sql, i, sq.Index)
			}
			got = append(got, sq.Deps)
		}
		if !slices.Equal(got, q.deps) || sel.Where.Deps != q.where {
			t.Errorf("%s: the subqueries read %+v and WHERE %+v, want %+v and %+v", q.sql, got, sel.Where.Deps, q.deps, q.where)
		}
	}
}

// The expression of a subquery runs the subquery through the Env, for the
// row of its evaluation: the query reads that row as the row of the level
// that encloses it, and the rows of the levels further out through the
// frames of the Env. Each evaluation runs the subquery again.
func TestAnExpressionRunsItsSubqueryForTheRowOfItsEvaluation(t *testing.T) {
	existsForTest(t)
	c := twoTables(t)
	i := types.Int64Value
	u := [][]types.Value{{i(1), i(10), types.ArrayValue(nil)}, {i(2), i(20), types.ArrayValue(nil)}}
	for _, q := range []struct {
		sql  string
		want []bool
		runs map[int]int
	}{
		// For each row of t: a row of u with ref = t.id.
		{"SELECT id FROM t WHERE test_exists((SELECT 1 AS one FROM u WHERE ref = t.id))", []bool{true, false, true}, map[int]int{0: 3}},
		// A row v of u with a row w of u whose id is the id of v, and whose
		// ref is the id of the row of t, two levels out. The subquery of v
		// stops at its first row, so the subquery of w runs once for the
		// first row of t, and two times for each of the others.
		{"SELECT id FROM t WHERE test_exists((SELECT 1 AS one FROM u AS v WHERE test_exists((SELECT 1 AS one FROM u AS w WHERE w.id = v.id AND w.ref = t.id))))", []bool{true, false, true}, map[int]int{0: 3, 1: 5}},
		// AND does not reach the subquery for a row whose id is not 10.
		{"SELECT id FROM t WHERE id = 10 AND test_exists((SELECT 1 AS one FROM u WHERE ref = t.id))", []bool{true, false, false}, map[int]int{0: 1}},
	} {
		sel := selectIn(t, q.sql, c)
		runner := &oneScan{rows: u, runs: map[int]int{}}
		env := &Env{Work: unlimited{}, Queries: runner}
		var got []bool
		for _, id := range []int64{10, 15, 20} {
			v, err := sel.Where.Eval([]types.Value{i(id), types.StringValue("a")}, env)
			if err != nil {
				t.Fatalf("%s for the id %d: %v", q.sql, id, err)
			}
			got = append(got, v.AsBool())
		}
		if !slices.Equal(got, q.want) {
			t.Errorf("%s = %v for the rows of t, want %v", q.sql, got, q.want)
		}
		for index, want := range q.runs {
			if runner.runs[index] != want {
				t.Errorf("%s runs the subquery %d %d times, want %d", q.sql, index, runner.runs[index], want)
			}
		}
	}
}

// A subquery with a Volatile expression is Volatile, and so is the
// expression that runs it. A Volatile expression of the query around a
// subquery does not make the subquery Volatile.
func TestASubqueryWithAVolatileExpressionIsVolatile(t *testing.T) {
	existsForTest(t)
	registerForTest(t, function{name: "test_volatile", volatile: true, compile: func(*binder, *syntax.Call, *scope) (*Expr, error) {
		return constantOf(types.Int64Value(1), types.Of(types.Int64)), nil
	}})
	c := twoTables(t)
	for _, q := range []struct {
		sql      string
		volatile []bool
		where    bool
	}{
		{"SELECT id FROM t WHERE test_exists((SELECT 1 AS one FROM u WHERE ref = test_volatile()))", []bool{true}, true},
		{"SELECT test_volatile() AS v FROM t WHERE test_exists((SELECT 1 AS one FROM u WHERE ref = 1))", []bool{false}, false},
		{"SELECT id FROM t WHERE test_volatile() = 1 AND test_exists((SELECT 1 AS one FROM u WHERE ref = 1))", []bool{false}, true},
		{"SELECT id FROM t WHERE test_exists((SELECT 1 AS one FROM u WHERE test_exists((SELECT test_volatile() AS v FROM u AS w))))", []bool{true, true}, true},
		{"SELECT id FROM t WHERE test_exists((SELECT 1 AS one FROM u WHERE test_exists((SELECT 1 AS one FROM u AS w)) AND ref = test_volatile()))", []bool{true, false}, true},
	} {
		sel := selectIn(t, q.sql, c)
		var got []bool
		for _, sq := range sel.Subqueries {
			got = append(got, sq.Volatile)
		}
		if !slices.Equal(got, q.volatile) || sel.Where.Volatile != q.where {
			t.Errorf("%s: the subqueries are Volatile %v and WHERE %t, want %v and %t", q.sql, got, sel.Where.Volatile, q.volatile, q.where)
		}
	}
}

// A step makes ORDER BY read the rows of the result with orderByResult: a
// name in ORDER BY is then the name of a column of the result, and its
// expression reads the slot of that column in a row of the result. A name
// of FROM that is no column of the result is not there. The scope of
// another SELECT part of a query is a sibling of the first: it has no name
// of the first, and the query still reads the levels that enclose it
// through both.
func TestOrderByReadsTheRowsOfTheResultWhenAStepSaysSo(t *testing.T) {
	c := twoTables(t)
	parsed, perr := syntax.Parse("SELECT name AS n, id + 1 AS next, id FROM t ORDER BY next DESC, n, id * 2")
	if perr != nil {
		t.Fatal(perr)
	}
	q := parsed.Statement.(*syntax.Query)
	bindPart := func() (*binder, selectPart) {
		b := &binder{catalog: Catalog{Uses: c, Reads: c}}
		sel, err := b.bindSelectPart(q.Selects[0], newScope(nil))
		if err != nil {
			t.Fatal(err)
		}
		return b, sel
	}
	b, sel := bindPart()
	keys, err := b.orderBy(q.OrderBy, sel)
	if err != nil {
		t.Fatal(err)
	}
	// The rows that the items read: an item with AS is the key itself, and
	// another key reads the slots of FROM.
	if keys[0].Value != sel.query.Items[1] || keys[1].Value != sel.query.Items[0] || keys[2].Value.Deps != (Deps{Items: 1}) || sel.query.OrderByResult {
		t.Errorf("ORDER BY of the rows of FROM binds to %+v", keys)
	}
	b, sel = bindPart()
	sel.orderByResult()
	if keys, err = b.orderBy(q.OrderBy, sel); err != nil {
		t.Fatal(err)
	}
	if !sel.query.OrderByResult || keys[0].Value.Slot != 1 || !keys[0].Desc || keys[1].Value.Slot != 0 {
		t.Errorf("ORDER BY of the rows of the result binds to the slots %d and %d, want 1 and 0", keys[0].Value.Slot, keys[1].Value.Slot)
	}
	row := []types.Value{types.StringValue("a"), types.Int64Value(8), types.Int64Value(7)}
	if v, err := keys[2].Value.Eval(row, &Env{Work: unlimited{}}); err != nil || v.AsInt64() != 14 {
		t.Errorf("the key id * 2 on a row of the result = %v, %v; want 14", v, err)
	}
	other, perr := syntax.Parse("SELECT id FROM t ORDER BY name")
	if perr != nil {
		t.Fatal(perr)
	}
	oq := other.Statement.(*syntax.Query)
	osel, err := b.bindSelectPart(oq.Selects[0], newScope(nil))
	if err != nil {
		t.Fatal(err)
	}
	osel.orderByResult()
	if _, err := b.orderBy(oq.OrderBy, osel); reasonOf(err) != reasons.ObjectNotFound {
		t.Errorf("ORDER BY name on a result with the column id alone: %v, want OBJECT_NOT_FOUND", err)
	}

	outer := newScope(nil)
	outer.put(tableRelation(Table{Object: "o", Schema: "public", Table: sel.query.From[0].Source.(*Table).Table}, nil))
	first := newScope(outer)
	first.put(tableRelation(*sel.query.From[0].Source.(*Table), nil))
	second := first.sibling()
	ref := func(parts ...string) *syntax.ColumnRef {
		r := &syntax.ColumnRef{}
		for _, p := range parts {
			r.Parts = append(r.Parts, &syntax.Ident{Name: p})
		}
		return r
	}
	if _, _, err := second.resolve(ref("t", "id")); reasonOf(err) != reasons.ObjectNotFound {
		t.Errorf("the sibling scope resolves t.id: %v, want OBJECT_NOT_FOUND", err)
	}
	if x, _, err := second.resolve(ref("o", "name")); err != nil || !x.Deps.Outer || first.level.outer != (Deps{Items: 1}) {
		t.Errorf("the sibling scope resolves o.name to %+v, %v, and the level reads %+v; want a column of the level outside, and its first item", x, err, first.level.outer)
	}
}

// Each clause and each expression that this server does not run fails with
// UNIMPLEMENTED in the step of its area.
func TestTheStepOfAClauseThatThisServerDoesNotRunFails(t *testing.T) {
	c := twoTables(t)
	for _, sql := range []string{
		"WITH w AS (SELECT id FROM t) SELECT id FROM w",
		"SELECT id FROM t UNION SELECT id FROM u",
		"SELECT id FROM t UNION ALL SELECT id FROM u",
		"SELECT name FROM t GROUP BY name",
		"SELECT name FROM t HAVING name = 'a'",
		"SELECT DISTINCT name FROM t",
		"SELECT x FROM unnest(ARRAY[1, 2]) AS x",
		"SELECT id FROM t ORDER BY 1",
		"EXPLAIN SELECT id FROM t",
		"INSERT INTO t SELECT id, name FROM t",
		"INSERT INTO t VALUES (1, 'a') RETURNING id",
		"UPDATE t SET name = 'b' RETURNING id",
		"DELETE FROM t RETURNING id",
	} {
		p, perr := syntax.Parse(sql)
		if perr != nil {
			t.Errorf("parse %q: %v", sql, perr)
			continue
		}
		if _, err := Bind(p, Catalog{Uses: c, Reads: c}, Request{}); reasonOf(err) != reasons.Unimplemented {
			t.Errorf("bind of %q: %v, want UNIMPLEMENTED", sql, err)
		}
	}
}
