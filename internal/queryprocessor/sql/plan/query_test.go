package plan

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// tables is a catalog with the namespace public and the tables of the map,
// by name.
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

// joined returns a catalog with the table t of pairs, and the table u:
//
//	u: id INT64, a INT64, PRIMARY KEY (id)
func joined(t *testing.T) tables {
	t.Helper()
	u := catalog.NewTable(8)
	for _, name := range []string{"id", "a"} {
		if _, err := u.AddColumn(name, types.Of(types.Int64)); err != nil {
			t.Fatal(err)
		}
	}
	if err := u.SetPrimaryKey("_pkey", []catalog.ColumnID{1}); err != nil {
		t.Fatal(err)
	}
	return tables{"t": pairs(t), "u": u}
}

// selectOf returns the SELECT sql after bind in the catalog c.
func selectOf(t *testing.T, c catalog.Reader, sql string, params ...types.Type) *bind.Select {
	t.Helper()
	p, perr := syntax.Parse(sql)
	if perr != nil {
		t.Fatalf("parse %q: %v", sql, perr)
	}
	s, err := bind.Bind(p, bind.Catalog{Uses: c, Reads: c}, bind.Request{Params: params})
	if err != nil {
		t.Fatalf("bind %q: %v", sql, err)
	}
	return s.(*bind.Select)
}

// shape returns the kinds of the node n and of the nodes under it.
func shape(n Node) string {
	name := strings.TrimPrefix(fmt.Sprintf("%T", n), "*plan.")
	if s, ok := n.(*Sort); ok && s.Store {
		name = "SortStore"
	}
	inputs := n.Inputs()
	if len(inputs) == 0 {
		return name
	}
	parts := make([]string, len(inputs))
	for i, in := range inputs {
		parts[i] = shape(in)
	}
	return name + "(" + strings.Join(parts, ", ") + ")"
}

// readsOf returns the reads of the plan p, as EXPLAIN shows them.
func readsOf(p Plan) []string {
	var out []string
	for _, r := range Reads(p) {
		out = append(out, r.String())
	}
	return out
}

// The range of a joined table takes the conditions of its ON and of WHERE
// that compare a column of its primary key with an expression of the items
// before it, of parameters, and of literals. A condition with a column of
// the table itself, or of an item after it, narrows nothing. The right
// table of a LEFT JOIN takes the conditions of its ON alone. The reads are
// in the order of the statement.
func TestTheRangeOfAJoinedTableFollowsItsOnAndWhere(t *testing.T) {
	c := joined(t)
	for _, q := range []struct {
		sql  string
		want []string
	}{
		{"SELECT * FROM u JOIN t ON t.a = u.a", []string{"TABLE public.u PRIMARY KEY ()", "TABLE public.t PRIMARY KEY (a)"}},
		{"SELECT * FROM u JOIN t ON u.a = t.a", []string{"TABLE public.u PRIMARY KEY ()", "TABLE public.t PRIMARY KEY (a)"}},
		{"SELECT * FROM u JOIN t ON t.a = u.a AND t.b > 'x' WHERE u.id = ? AND t.c = 1", []string{"TABLE public.u PRIMARY KEY (id)", "TABLE public.t PRIMARY KEY (a, b)"}},
		{"SELECT * FROM u JOIN t ON t.a = u.a WHERE t.b = 'x' AND u.id < 9", []string{"TABLE public.u PRIMARY KEY (id)", "TABLE public.t PRIMARY KEY (a, b)"}},
		{"SELECT * FROM u JOIN t ON TRUE WHERE t.a = u.id + 1 AND t.b BETWEEN 'a' AND 'b'", []string{"TABLE public.u PRIMARY KEY ()", "TABLE public.t PRIMARY KEY (a, b)"}},
		{"SELECT * FROM u CROSS JOIN t WHERE t.a = u.a", []string{"TABLE public.u PRIMARY KEY ()", "TABLE public.t PRIMARY KEY (a)"}},
		// The first item reads no row of a later item.
		{"SELECT * FROM t JOIN u ON t.a = u.a", []string{"TABLE public.t PRIMARY KEY ()", "TABLE public.u PRIMARY KEY ()"}},
		{"SELECT * FROM t JOIN u ON u.id = t.c WHERE t.a = u.a", []string{"TABLE public.t PRIMARY KEY ()", "TABLE public.u PRIMARY KEY (id)"}},
		// A column of the table itself is no value of its range.
		{"SELECT * FROM u JOIN t ON t.a = t.c", []string{"TABLE public.u PRIMARY KEY ()", "TABLE public.t PRIMARY KEY ()"}},
		{"SELECT * FROM u JOIN t ON t.a = u.a OR t.a = 1", []string{"TABLE public.u PRIMARY KEY ()", "TABLE public.t PRIMARY KEY ()"}},
		// The right table of a LEFT JOIN takes its ON alone, and the table
		// on its left takes WHERE.
		{"SELECT * FROM u LEFT JOIN t ON t.a = u.a WHERE t.b = 'x' AND u.id = 1", []string{"TABLE public.u PRIMARY KEY (id)", "TABLE public.t PRIMARY KEY (a)"}},
		{"SELECT * FROM u LEFT JOIN t ON t.a = u.a AND t.b = 'x'", []string{"TABLE public.u PRIMARY KEY ()", "TABLE public.t PRIMARY KEY (a, b)"}},
		{"SELECT * FROM u LEFT JOIN t ON TRUE WHERE t.a = 1", []string{"TABLE public.u PRIMARY KEY ()", "TABLE public.t PRIMARY KEY ()"}},
		// A table after a LEFT JOIN takes WHERE again, and reads the items
		// before it.
		{"SELECT * FROM u LEFT JOIN t ON t.a = u.a JOIN u AS v ON v.id = t.c WHERE v.id > 3", []string{"TABLE public.u PRIMARY KEY ()", "TABLE public.t PRIMARY KEY (a)", "TABLE public.u PRIMARY KEY (id)"}},
		{"SELECT * FROM t AS x JOIN t AS y ON y.a = x.c AND y.b = x.b", []string{"TABLE public.t PRIMARY KEY ()", "TABLE public.t PRIMARY KEY (a, b)"}},
	} {
		p := Build(selectOf(t, c, q.sql, types.Of(types.Int64)))
		if got := readsOf(p); !slices.Equal(got, q.want) {
			t.Errorf("the reads of %q = %q, want %q", q.sql, got, q.want)
		}
	}
}

// The executor evaluates the ends of the range of a joined table for the
// row of the items before it: the values of the range read the slots of
// that row.
func TestTheEndsOfTheRangeOfAJoinedTableReadTheRowOfTheItemsBeforeIt(t *testing.T) {
	c := joined(t)
	p := Build(selectOf(t, c, "SELECT * FROM u JOIN u AS v ON TRUE JOIN t ON t.a = u.a + v.a AND t.b >= ?", types.Of(types.String)))
	scans := Scans(p)
	if len(scans) != 3 {
		t.Fatalf("the plan has %d scans, want 3", len(scans))
	}
	r := scans[2].Range
	if len(r.Columns) != 2 || len(r.Columns[0].Equal) != 1 || len(r.Columns[0].Equal[0]) != 1 || len(r.Columns[1].Lower) != 1 || len(r.Columns[1].Upper) != 0 || !r.Columns[1].Lower[0].Inclusive {
		t.Fatalf("the range of t is %+v, want one value of the key and one lower end", r)
	}
	i := types.Int64Value
	left := []types.Value{i(1), i(30), i(2), i(4)}
	env := &bind.Env{Params: []types.Value{types.StringValue("m")}, Work: unlimited{}}
	if v, err := r.Columns[0].Equal[0][0].Eval(left, env); err != nil || v.AsInt64() != 34 {
		t.Errorf("the value of the key for the row of u and v = %v, %v; want 34", v, err)
	}
	if v, err := r.Columns[1].Lower[0].Value.Eval(left, env); err != nil || v.AsString() != "m" {
		t.Errorf("the lower end = %v, %v; want the value of the parameter", v, err)
	}
}

// The nodes of a query run the clauses in one order: the items of FROM in
// a join, WHERE, the sort, LIMIT and OFFSET, and the items of the SELECT
// last. A join evaluates WHERE itself, and a query of one table or of none
// has a node for it. A query with no FROM has one row. A sort is not there
// when the rows of the first table are in the order of ORDER BY, and it
// stores its keys only when an item of the SELECT takes one.
func TestTheNodesOfAQueryRunItsClausesInOneOrder(t *testing.T) {
	c := joined(t)
	for _, q := range []struct {
		sql   string
		want  string
		width int
	}{
		{"SELECT 1 AS one", "Project(OneRow)", 1},
		{"SELECT 1 AS one WHERE FALSE", "Project(Filter(OneRow))", 1},
		{"SELECT a FROM t", "Project(Scan)", 1},
		{"SELECT a, b FROM t WHERE c = 1 LIMIT 1", "Project(Limit(Filter(Scan)))", 2},
		{"SELECT a FROM t ORDER BY c", "Project(Sort(Scan))", 1},
		{"SELECT a FROM t ORDER BY c LIMIT 2 OFFSET 1", "Project(Limit(Sort(Scan)))", 1},
		{"SELECT c AS x, a FROM t ORDER BY x", "Project(SortStore(Scan))", 2},
		{"SELECT c + 1 AS x, a FROM t WHERE a > 1 ORDER BY b, x DESC", "Project(SortStore(Filter(Scan)))", 2},
		// The rows of a scan are in the order of the primary key.
		{"SELECT c FROM t ORDER BY a", "Project(Scan)", 1},
		{"SELECT c FROM t WHERE c > 1 ORDER BY a, b LIMIT 3", "Project(Limit(Filter(Scan)))", 1},
		{"SELECT c FROM t ORDER BY b", "Project(Sort(Scan))", 1},
		{"SELECT c FROM t ORDER BY a DESC", "Project(Sort(Scan))", 1},
		{"SELECT * FROM u JOIN t ON t.a = u.a", "Project(Join(Scan, Scan))", 5},
		{"SELECT u.id FROM u JOIN t ON t.a = u.a LEFT JOIN u AS v ON TRUE WHERE v.id IS NULL", "Project(Join(Scan, Scan, Scan))", 1},
		// A join keeps the order of the rows of its first item.
		{"SELECT t.c FROM u JOIN t ON t.a = u.a WHERE t.c > 1 ORDER BY u.id LIMIT 1", "Project(Limit(Join(Scan, Scan)))", 1},
		{"SELECT t.c FROM u JOIN t ON t.a = u.a ORDER BY t.a", "Project(Sort(Join(Scan, Scan)))", 1},
		{"SELECT t.c AS x FROM u JOIN t ON t.a = u.a ORDER BY x, u.id", "Project(SortStore(Join(Scan, Scan)))", 1},
	} {
		p := Build(selectOf(t, c, q.sql)).(*Select)
		if got := shape(p.Root); got != q.want || p.Root.Width() != q.width {
			t.Errorf("the nodes of %q are %s with the width %d, want %s with the width %d", q.sql, got, p.Root.Width(), q.want, q.width)
		}
	}
	p := Build(selectOf(t, c, "SELECT t.c AS x FROM u JOIN t ON t.a = u.a ORDER BY x, u.id")).(*Select)
	sort := p.Root.(*Project).Input.(*Sort)
	if sort.Input.Width() != 5 || sort.Width() != 7 || p.Root.(*Project).Items[0].Slot != 5 {
		t.Errorf("the sort has the widths %d and %d, and the item reads the slot %d; want 5, 7, and the slot 5 of the first key", sort.Input.Width(), sort.Width(), p.Root.(*Project).Items[0].Slot)
	}
}

// A join evaluates each term of WHERE after the first item at which the
// row has every column that the term reads, so that a row that the term
// removes joins no further item. The terms keep their order: a term is
// never before the item of the term before it. A term that reads no column
// is a term of the first item. A Volatile term has a value for each row of
// the whole join, so it is a term of the last item, and so are the terms
// after it. A WHERE that is no AND is one term.
func TestAJoinEvaluatesEachTermOfWhereAfterTheFirstItemThatHasItsColumns(t *testing.T) {
	c := joined(t)
	for _, q := range []struct {
		sql string
		// want is the number of the terms of each item.
		want []int
	}{
		{"SELECT u.id FROM u JOIN t ON TRUE", []int{0, 0}},
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE u.a = 1", []int{1, 0}},
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE t.c = 1", []int{0, 1}},
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE u.a = 1 AND u.id > 2 AND t.c = 2", []int{2, 1}},
		// A term after a term of a later item stays after it.
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE u.a = 1 AND t.c = 2 AND u.id = 3", []int{1, 2}},
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE t.c = 2 AND u.a = 1", []int{0, 2}},
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE u.a = t.c AND u.a = 1", []int{0, 2}},
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE u.a = 1 OR t.c = 2", []int{0, 1}},
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE (u.a = 1 OR u.a = 2) AND (t.c = 2 AND u.id = 1)", []int{1, 1}},
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE 1 = 2 AND t.c = 2", []int{1, 1}},
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE NOT (u.a = 1 AND t.c = 2)", []int{0, 1}},
		{"SELECT u.id FROM u JOIN t ON TRUE JOIN u AS v ON TRUE WHERE u.a = 1 AND u.id = 2 AND v.a = u.a AND t.c = 1", []int{2, 0, 2}},
		{"SELECT u.id FROM u JOIN t ON TRUE JOIN u AS v ON TRUE WHERE u.a = 1 AND t.c = u.a AND t.c = 1 AND v.a = 1 AND u.id = 2", []int{1, 2, 2}},
		{"SELECT u.id FROM u JOIN t ON TRUE JOIN u AS v ON TRUE WHERE v.a = 1", []int{0, 0, 1}},
		// WHERE reads the row of a LEFT JOIN after the join, with the
		// values of a row that joins nothing.
		{"SELECT u.id FROM u LEFT JOIN t ON t.a = u.a WHERE u.id = 1 AND t.c IS NULL", []int{1, 1}},
		{"SELECT u.id FROM u LEFT JOIN t ON t.a = u.a JOIN u AS v ON TRUE WHERE t.c IS NULL AND u.id = 1", []int{0, 2, 0}},
		{"SELECT u.id FROM u JOIN t ON TRUE JOIN u AS v ON TRUE WHERE u.a = 1 AND uuidv4() = uuidv4() AND u.id = 2", []int{1, 0, 2}},
		{"SELECT u.id FROM u JOIN t ON TRUE WHERE uuidv7() > uuidv7()", []int{0, 1}},
	} {
		sel := selectOf(t, c, q.sql)
		join := Build(sel).(*Select).Root.(*Project).Input.(*Join)
		var got []int
		var placed []*bind.Expr
		for _, item := range join.Items {
			got = append(got, len(item.Where))
			placed = append(placed, item.Where...)
		}
		if !slices.Equal(got, q.want) || !slices.Equal(placed, terms(sel.Where)) {
			t.Errorf("the items of %q have %v terms of WHERE, want %v, with the terms in their order", q.sql, got, q.want)
		}
	}
}

// A query whose ORDER BY reads the rows of its result evaluates the items
// of the SELECT first, and sorts their values: the sort is above the items,
// and LIMIT above the sort.
func TestAQueryThatSortsTheRowsOfItsResultEvaluatesItsItemsFirst(t *testing.T) {
	c := joined(t)
	for sql, want := range map[string]string{
		"SELECT c AS x, a FROM t":                    "Project(Scan)",
		"SELECT c AS x, a FROM t ORDER BY x":         "Sort(Project(Scan))",
		"SELECT c AS x, a FROM t WHERE a > 1":        "Project(Filter(Scan))",
		"SELECT c AS x, a FROM t ORDER BY x LIMIT 1": "Limit(Sort(Project(Scan)))",
		"SELECT c AS x, a FROM t LIMIT 1":            "Limit(Project(Scan))",
	} {
		sel := selectOf(t, c, sql)
		// The key reads the slot of the column x of the result.
		for i := range sel.Order {
			sel.Order[i].Value = sel.Items[0].Stored(0)
		}
		sel.OrderByResult = true
		p := Build(sel).(*Select)
		if got := shape(p.Root); got != want || p.Root.Width() != 2 {
			t.Errorf("the nodes of %q are %s with the width %d, want %s with the width 2", sql, got, p.Root.Width(), want)
		}
	}
}

// The plan of a statement holds the plan of each of its subqueries, at the
// Index of the subquery. The reads of the statement are the scans of its
// nodes and of the nodes of its subqueries, in the order in which the
// tables appear in the text. A node that two nodes read gives its scans
// once.
func TestTheReadsOfAPlanAreInTheOrderOfTheText(t *testing.T) {
	c := joined(t)
	// The spaces put the table of each subquery at an offset of its own:
	// the table u of first is between the two tables of sel, and the table
	// t of second is after them.
	sel := selectOf(t, c, "SELECT * FROM t CROSS JOIN               u")
	first := selectOf(t, c, "SELECT a FROM            u WHERE id = 1")
	second := selectOf(t, c, "SELECT c FROM                                     t WHERE a = 1 AND b = 'x'")
	sel.Subqueries = []*bind.Subquery{{Index: 0, Query: &second.Query}, {Index: 1, Query: &first.Query}}
	p := Build(sel)
	if subs := Subqueries(p); len(subs) != 2 || shape(subs[0]) != "Project(Filter(Scan))" || subs[0].(*Project).Input.(*Filter).Input.(*Scan).Table.Name != "public.t" {
		t.Fatalf("the plan has the subqueries %v, want the plan of each at its Index", subs)
	}
	const (
		whole  = "TABLE public.t PRIMARY KEY ()"
		inner1 = "TABLE public.u PRIMARY KEY (id)"
		inner2 = "TABLE public.t PRIMARY KEY (a, b)"
	)
	if got, want := readsOf(p), []string{whole, inner1, "TABLE public.u PRIMARY KEY ()", inner2}; !slices.Equal(got, want) {
		t.Errorf("the reads of the statement with its subqueries = %q, want %q", got, want)
	}
	// The table of an UPDATE and of a DELETE is before every other table,
	// and an INSERT scans no table itself.
	table := *sel.From[0].Source.(*bind.Table)
	for _, c := range []struct {
		s    bind.Statement
		want []string
	}{
		{&bind.Update{Table: table, Nested: sel.Nested}, []string{whole, inner1, inner2}},
		{&bind.Delete{Table: table, Nested: sel.Nested}, []string{whole, inner1, inner2}},
		{&bind.Insert{Table: table, Nested: sel.Nested}, []string{inner1, inner2}},
	} {
		p := Build(c.s)
		if got := readsOf(p); len(Subqueries(p)) != 2 || !slices.Equal(got, c.want) {
			t.Errorf("the plan of %T has %d subqueries and the reads %q, want 2 and %q", c.s, len(Subqueries(p)), got, c.want)
		}
	}
	scan := &Scan{Table: *sel.From[0].Source.(*bind.Table), At: 3}
	shared := &Select{Root: &Join{Items: []JoinItem{{Input: &Filter{Input: scan}}, {Input: &Limit{Input: scan}}}}}
	if got := Scans(shared); len(got) != 1 || got[0] != scan {
		t.Errorf("the scans of a plan whose two nodes read one scan = %v, want the scan once", got)
	}
}

// The node of an item of FROM comes from the function of the type of its
// source. A source with no function is a defect of the program, and stops
// it.
func TestAnItemOfFromWithNoFunctionForItsSourceStopsThePlan(t *testing.T) {
	sel := selectOf(t, joined(t), "SELECT * FROM t")
	sel.From[0].Source = nil
	defer func() {
		if recover() == nil {
			t.Error("the plan of an item with no source did not stop")
		}
	}()
	Build(sel)
}
