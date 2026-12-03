package exec

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// probe is a node of the tests. It passes its rows, each with the size
// size, and records how the executor runs it.
type probe struct {
	// rows returns the rows of one run, for the left row of the run, each
	// with width values, or with one value when width is 0.
	rows  func(left []types.Value) [][]types.Value
	width int
	size  int
	// hold is the number of the bytes that each run holds in the account.
	hold int
	// query is the subquery that each run runs before its rows, or nil.
	query *bind.Subquery
	// starts counts the runs, and passed the rows that the runs passed.
	starts, passed int
	// envs holds the Env of each run, and lefts a copy of its left row,
	// when trace is true.
	trace bool
	envs  []*bind.Env
	lefts [][]types.Value
	// err is the error of each run after its rows, or nil.
	err error
}

func (*probe) Inputs() []plan.Node { return nil }
func (n *probe) Width() int        { return max(n.width, 1) }

// fixed returns a probe that passes the rows of the INT64 values vs, each
// with the size 10.
func fixed(vs ...int64) *probe {
	rows := make([][]types.Value, len(vs))
	for i, v := range vs {
		rows[i] = []types.Value{types.Int64Value(v)}
	}
	return &probe{rows: func([]types.Value) [][]types.Value { return rows }, size: 10}
}

func init() {
	register(func(r *run, n *probe, env *bind.Env, left []types.Value, out emit) error {
		n.starts++
		if n.trace {
			n.envs = append(n.envs, env)
			// The left row is the row of the node only while the node runs.
			n.lefts = append(n.lefts, slices.Clone(left))
		}
		if err := r.acct.Hold(n.hold); err != nil {
			return err
		}
		if n.query != nil {
			if err := env.Queries.Run(n.query, left, env, func([]types.Value, int) (bool, error) { return true, nil }); err != nil {
				return err
			}
		}
		for _, row := range n.rows(left) {
			n.passed++
			if more, err := out(row, n.size); err != nil || !more {
				return err
			}
		}
		return n.err
	})
}

// slot returns the expression that reads the slot k of a row.
func slot(k int) *bind.Expr { return new(bind.Expr).Stored(k) }

// newRunOf returns a statement with the nodes subqueries of its subqueries.
func newRunOf(t *testing.T, subqueries ...plan.Node) *run {
	r := sortRun(t, func() error { return nil })
	r.subqueries = subqueries
	return r
}

// collect runs the node n in r, and returns its rows, each as the text of
// its values and its size.
func collect(t *testing.T, r *run, n plan.Node) []string {
	t.Helper()
	var got []string
	var kept [][]types.Value
	err := r.rows(n, &bind.Env{Work: r.acct, Queries: r}, nil, func(row []types.Value, size int) (bool, error) {
		kept = append(kept, row)
		got = append(got, fmt.Sprintf("%s/%d", text(row), size))
		return true, nil
	})
	if err != nil {
		t.Fatalf("the run of the node: %v", err)
	}
	// A row that a node passed does not change after the call.
	for i, row := range kept {
		if want, _, _ := strings.Cut(got[i], "/"); text(row) != want {
			t.Errorf("the row %d is %s after the run, and was %s when the node passed it", i, text(row), want)
		}
	}
	return got
}

// text returns the values of row: each INT64, TRUE or FALSE, or NULL.
func text(row []types.Value) string {
	parts := make([]string, len(row))
	for i, v := range row {
		switch {
		case v.IsNull():
			parts[i] = "NULL"
		case v.Kind() == types.Bool:
			parts[i] = fmt.Sprint(v.AsBool())
		default:
			parts[i] = fmt.Sprint(v.AsInt64())
		}
	}
	return strings.Join(parts, ",")
}

// unknown is a node with no function.
type unknown struct{ plan.OneRow }

// The executor runs a node with the function of its type. A node with no
// function fails the statement, and a second function for one type stops
// the program at its start.
func TestTheExecutorRunsANodeWithTheFunctionOfItsType(t *testing.T) {
	r := newRunOf(t)
	if got := collect(t, r, &plan.OneRow{}); !slices.Equal(got, []string{"/0"}) {
		t.Errorf("OneRow passes %q, want one row with no value", got)
	}
	err := r.rows(&unknown{}, &bind.Env{}, nil, func([]types.Value, int) (bool, error) { return true, nil })
	if err == nil || errors.As(err, new(*dberr.Error)) {
		t.Errorf("the run of a node with no function = %v, want an error that is no error of a request", err)
	}
	defer func() {
		if recover() == nil {
			t.Error("a second function for the node OneRow did not stop the program")
		}
	}()
	register((*run).oneRow)
}

// A join runs each item again for each row of the items before it, with
// that row as its left row, and passes the rows that it joins, each with
// the sum of the sizes of its rows. It joins a row when ON is TRUE. A row
// of the items before the item of a LEFT JOIN that joins no row joins the
// values of the item that have nothing, and counts no size for them.
func TestAJoinRunsEachItemForEachRowOfTheItemsBeforeIt(t *testing.T) {
	// The second item passes, for the left row n, the rows n*10+1 up to
	// n*10+n-1: no row for 1, one row for 2, and two rows for 3.
	second := func() *probe {
		return &probe{size: 7, trace: true, rows: func(left []types.Value) [][]types.Value {
			var rows [][]types.Value
			for k := int64(1); k < left[0].AsInt64(); k++ {
				rows = append(rows, []types.Value{types.Int64Value(left[0].AsInt64()*10 + k)})
			}
			return rows
		}}
	}
	none := []types.Value{types.Null()}
	for _, c := range []struct {
		name  string
		items func(a, b *probe) []plan.JoinItem
		want  []string
		// starts is the number of the runs of the second item.
		starts int
	}{
		{"CROSS JOIN", func(a, b *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a}, {Input: b, Kind: syntax.JoinCross}}
		}, []string{"2,21/17", "3,31/17", "3,32/17"}, 3},
		{"LEFT JOIN", func(a, b *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a}, {Input: b, Kind: syntax.JoinLeft, None: none}}
		}, []string{"1,NULL/10", "2,21/17", "3,31/17", "3,32/17"}, 3},
		{"INNER JOIN and a third item", func(a, b *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a}, {Input: b, Kind: syntax.JoinInner}, {Input: fixed(8, 9), Kind: syntax.JoinCross}}
		}, []string{"2,21,8/27", "2,21,9/27", "3,31,8/27", "3,31,9/27", "3,32,8/27", "3,32,9/27"}, 3},
		{"LEFT JOIN and a third item", func(a, b *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a}, {Input: b, Kind: syntax.JoinLeft, None: none}, {Input: fixed(8), Kind: syntax.JoinLeft, None: none}}
		}, []string{"1,NULL,8/20", "2,21,8/27", "3,31,8/27", "3,32,8/27"}, 3},
	} {
		a, b := fixed(1, 2, 3), second()
		r := newRunOf(t)
		if got := collect(t, r, &plan.Join{Items: c.items(a, b)}); !slices.Equal(got, c.want) || b.starts != c.starts || a.starts != 1 {
			t.Errorf("%s passes %q with %d runs of the second item, want %q with %d", c.name, got, b.starts, c.want, c.starts)
		}
		for i, left := range b.lefts {
			if text(left) != fmt.Sprint(i+1) {
				t.Errorf("%s: the run %d of the second item has the left row %s, want %d", c.name, i, text(left), i+1)
			}
		}
		if r.acct.Memory() != 0 {
			t.Errorf("%s holds %d bytes, want 0: a join holds no row", c.name, r.acct.Memory())
		}
	}
	// ON reads the joined row: the slot 2 holds the condition. A row for
	// which it is FALSE or NULL does not join.
	on := func(kind syntax.JoinKind, none []types.Value) []string {
		t.Helper()
		b := &probe{size: 7, width: 2, rows: func(left []types.Value) [][]types.Value {
			n := left[0].AsInt64()
			return [][]types.Value{
				{types.Int64Value(n*10 + 1), types.BoolValue(n == 1)},
				{types.Int64Value(n*10 + 2), types.Null()},
				{types.Int64Value(n*10 + 3), types.BoolValue(n != 2)},
			}
		}}
		return collect(t, newRunOf(t), &plan.Join{Items: []plan.JoinItem{{Input: fixed(1, 2, 3)}, {Input: b, Kind: kind, On: slot(2), None: none}}})
	}
	if got, want := on(syntax.JoinInner, nil), []string{"1,11,true/17", "1,13,true/17", "3,33,true/17"}; !slices.Equal(got, want) {
		t.Errorf("INNER JOIN with ON passes %q, want %q", got, want)
	}
	if got, want := on(syntax.JoinLeft, []types.Value{types.Null(), types.Null()}), []string{"1,11,true/17", "1,13,true/17", "2,NULL,NULL/10", "3,33,true/17"}; !slices.Equal(got, want) {
		t.Errorf("LEFT JOIN with ON passes %q, want %q", got, want)
	}
}

// failing returns a condition that fails with DIVISION_BY_ZERO at each
// evaluation.
func failing(t *testing.T) *bind.Expr {
	t.Helper()
	parsed, perr := syntax.Parse("SELECT 1 AS one WHERE 1 / 0 = 1")
	if perr != nil {
		t.Fatal(perr)
	}
	s, err := bind.Bind(parsed, bind.Catalog{}, bind.Request{})
	if err != nil {
		t.Fatal(err)
	}
	return s.(*bind.Select).Where
}

// pairs returns a probe of rows of two values: for each pair of vs, an
// INT64 and a condition. A condition is TRUE, FALSE, or nil for NULL.
func pairs(vs ...any) *probe {
	var rows [][]types.Value
	for i := 0; i < len(vs); i += 2 {
		cond := types.Null()
		if b, ok := vs[i+1].(bool); ok {
			cond = types.BoolValue(b)
		}
		rows = append(rows, []types.Value{types.Int64Value(int64(vs[i].(int))), cond})
	}
	return &probe{rows: func([]types.Value) [][]types.Value { return rows }, width: 2, size: 10, trace: true}
}

// A join evaluates the terms of WHERE of an item for each row of the items
// up to it, in their order, and joins the items after it only to a row for
// which each term is TRUE: it does not run them for another row. WHERE
// reads the row of a LEFT JOIN after the join: a term of its item reads the
// values of a row that joins nothing.
func TestAJoinRunsNoLaterItemForARowThatATermOfWhereRemoves(t *testing.T) {
	// The second item passes, for the left row n, the rows n*10+1, with
	// TRUE, and n*10+2, with FALSE.
	second := func() *probe {
		return &probe{size: 7, width: 2, trace: true, rows: func(left []types.Value) [][]types.Value {
			n := left[0].AsInt64()
			return [][]types.Value{{types.Int64Value(n*10 + 1), types.BoolValue(true)}, {types.Int64Value(n*10 + 2), types.BoolValue(false)}}
		}}
	}
	a, b, c := pairs(1, true, 2, false, 3, nil, 4, true), second(), fixed(9)
	join := &plan.Join{Items: []plan.JoinItem{
		{Input: a, Where: []*bind.Expr{slot(1)}},
		{Input: b, Kind: syntax.JoinCross, Where: []*bind.Expr{slot(1), slot(3)}},
		{Input: c, Kind: syntax.JoinCross},
	}}
	if got, want := collect(t, newRunOf(t), join), []string{"1,true,11,true,9/27", "4,true,41,true,9/27"}; !slices.Equal(got, want) || b.starts != 2 || c.starts != 2 {
		t.Errorf("the join passes %q after %d runs of its second item and %d of its third, want %q after 2 and 2", got, b.starts, c.starts, want)
	}
	if got := []string{text(b.lefts[0]), text(b.lefts[1])}; !slices.Equal(got, []string{"1,true", "4,true"}) {
		t.Errorf("the second item ran for the rows %q, want the rows 1 and 4", got)
	}

	// The second item joins no row to the row 2: ON is FALSE for its rows.
	none := []types.Value{types.Null(), types.Null()}
	for _, q := range []struct {
		name  string
		where *bind.Expr
		want  []string
	}{
		{"a value of the right item", slot(3), []string{"1,true,11,true/17"}},
		{"a value of the left item", slot(1), []string{"1,true,11,true/17", "2,true,NULL,NULL/10"}},
	} {
		b := &probe{size: 7, width: 2, rows: func(left []types.Value) [][]types.Value {
			n := left[0].AsInt64()
			return [][]types.Value{{types.Int64Value(n*10 + 1), types.BoolValue(n == 1)}}
		}}
		left := &plan.Join{Items: []plan.JoinItem{
			{Input: pairs(1, true, 2, true)},
			{Input: b, Kind: syntax.JoinLeft, On: slot(3), None: none, Where: []*bind.Expr{q.where}},
		}}
		if got := collect(t, newRunOf(t), left); !slices.Equal(got, q.want) {
			t.Errorf("a LEFT JOIN whose WHERE reads %s passes %q, want %q", q.name, got, q.want)
		}
	}
}

// A term of WHERE that fails for a row of the first items fails the
// statement only when the row is part of a row of the whole join: the
// statement evaluates its WHERE for those rows alone. The join then runs
// the items after the term with no further term of WHERE, as the term that
// fails is before them. A row that the items after it do not join fails
// nothing, and the rows after it are evaluated as before.
func TestATermOfWhereFailsAJoinOnlyForARowOfTheWholeJoin(t *testing.T) {
	// only returns an item that passes, for each left row whose first value
	// is in ns, one row with that value times ten and the condition cond.
	only := func(cond bool, ns ...int64) *probe {
		return &probe{size: 7, width: 2, trace: true, rows: func(left []types.Value) [][]types.Value {
			if n := left[0].AsInt64(); slices.Contains(ns, n) {
				return [][]types.Value{{types.Int64Value(n * 10), types.BoolValue(cond)}}
			}
			return nil
		}}
	}
	fails := failing(t)
	for _, q := range []struct {
		name string
		a, b *probe
		// items returns the items of the join of a, b, and c.
		items func(a, b, c *probe) []plan.JoinItem
		fail  bool
		// read is the number of the rows of a that the join read, and
		// runs the number of the runs of b and of c.
		read, runsB, runsC int
	}{
		{"a term of the first item, and a row of the join for the row 2", pairs(1, true, 2, true, 3, true), only(true, 2), func(a, b, c *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a, Where: []*bind.Expr{fails}}, {Input: b, Kind: syntax.JoinCross}, {Input: c, Kind: syntax.JoinCross}}
		}, true, 2, 2, 1},
		{"a term of the first item, and no row of the join", pairs(1, true, 2, true, 3, true), only(true), func(a, b, c *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a, Where: []*bind.Expr{fails}}, {Input: b, Kind: syntax.JoinCross}, {Input: c, Kind: syntax.JoinCross}}
		}, false, 3, 3, 0},
		// The term that fails is before the term of the second item, which
		// is FALSE.
		{"a term of the first item before a term of the second", pairs(1, true), only(false, 1), func(a, b, c *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a, Where: []*bind.Expr{fails}}, {Input: b, Kind: syntax.JoinCross, Where: []*bind.Expr{slot(3)}}, {Input: c, Kind: syntax.JoinCross}}
		}, true, 1, 1, 1},
		{"a row with nothing of a LEFT JOIN", pairs(1, true, 2, true), only(true), func(a, b, c *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a, Where: []*bind.Expr{fails}}, {Input: b, Kind: syntax.JoinLeft, None: []types.Value{types.Null(), types.Null()}}, {Input: c, Kind: syntax.JoinCross}}
		}, true, 1, 1, 1},
		{"a term of the last item", pairs(1, true, 2, true), only(true, 2), func(a, b, c *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a}, {Input: b, Kind: syntax.JoinCross}, {Input: c, Kind: syntax.JoinCross, Where: []*bind.Expr{fails}}}
		}, true, 2, 2, 1},
		// The term before the one that fails is FALSE for the row 2, and
		// the items after the first join nothing to the row 1.
		{"a term after a term that is FALSE", pairs(1, true, 2, false, 3, false), only(true, 2, 3), func(a, b, c *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a, Where: []*bind.Expr{slot(1), fails}}, {Input: b, Kind: syntax.JoinCross}, {Input: c, Kind: syntax.JoinCross}}
		}, false, 3, 1, 0},
		{"a row after a row that fails nothing", pairs(1, true, 2, false, 3, true), only(true, 2, 3), func(a, b, c *probe) []plan.JoinItem {
			return []plan.JoinItem{{Input: a, Where: []*bind.Expr{slot(1), fails}}, {Input: b, Kind: syntax.JoinCross}, {Input: c, Kind: syntax.JoinCross}}
		}, true, 3, 2, 1},
	} {
		c := fixed(7)
		rows := 0
		err := newRunOf(t).rows(&plan.Join{Items: q.items(q.a, q.b, c)}, &bind.Env{}, nil, func([]types.Value, int) (bool, error) {
			rows++
			return true, nil
		})
		e, _ := errors.AsType[*dberr.Error](err)
		if failed := e != nil && e.Reason() == reasons.DivisionByZero; failed != q.fail || (err != nil) != q.fail || rows != 0 {
			t.Errorf("%s: the join = %v with %d rows, want DIVISION_BY_ZERO %t, and no row", q.name, err, rows, q.fail)
		}
		if q.a.passed != q.read || q.b.starts != q.runsB || c.starts != q.runsC {
			t.Errorf("%s: the join read %d rows of its first item, and ran its second %d times and its third %d times; want %d, %d, and %d", q.name, q.a.passed, q.b.starts, c.starts, q.read, q.runsB, q.runsC)
		}
	}
}

// A join holds one row for all its items, and each row that it passes is a
// copy of it. So the memory of a run grows with the number of the items,
// and not with its square: a statement with thousands of joins runs in the
// memory of its rows.
func TestTheMemoryOfAJoinGrowsWithTheNumberOfItsItems(t *testing.T) {
	const items = 2000
	join := &plan.Join{}
	for range items {
		join.Items = append(join.Items, plan.JoinItem{Input: fixed(1), Kind: syntax.JoinCross})
	}
	r := newRunOf(t)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rows := 0
	err := r.rows(join, &bind.Env{}, nil, func(row []types.Value, size int) (bool, error) {
		rows++
		if len(row) != items || size != 10*items {
			t.Errorf("the join passes a row of %d values with the size %d, want %d and %d", len(row), size, items, 10*items)
		}
		return true, nil
	})
	runtime.ReadMemStats(&after)
	if err != nil || rows != 1 {
		t.Fatalf("the join of %d items = %v with %d rows, want one row", items, err, rows)
	}
	// A run that built a new row for the items before each item would
	// allocate two million values, which are over 32 MiB.
	if got := after.TotalAlloc - before.TotalAlloc; got > 8<<20 {
		t.Errorf("the join of %d items allocated %d bytes, want under 8 MiB", items, got)
	}
}

// A node stops the nodes under it when its receiver takes no more row:
// LIMIT reads no row after its last, and no row at all for LIMIT 0, and a
// join stops each of its items. An error of a node, and of the receiver,
// ends the run with that error.
func TestANodeStopsItsInputsWhenItsReceiverTakesNoMoreRow(t *testing.T) {
	count := func(n int64) *bind.Expr {
		t.Helper()
		parsed, perr := syntax.Parse(fmt.Sprintf("SELECT 1 AS one LIMIT %d", n))
		if perr != nil {
			t.Fatal(perr)
		}
		s, err := bind.Bind(parsed, bind.Catalog{}, bind.Request{})
		if err != nil {
			t.Fatal(err)
		}
		return s.(*bind.Select).Limit
	}
	for _, c := range []struct {
		limit, offset int64
		want          []string
		passed        int
	}{
		{2, -1, []string{"1/10", "2/10"}, 2},
		{2, 1, []string{"2/10", "3/10"}, 3},
		{0, -1, nil, 0},
		{9, 3, []string{"4/10"}, 4},
		{-1, 2, []string{"3/10", "4/10"}, 4},
	} {
		in := fixed(1, 2, 3, 4)
		n := &plan.Limit{Input: in}
		if c.limit >= 0 {
			n.Limit = count(c.limit)
		}
		if c.offset >= 0 {
			n.Offset = count(c.offset)
		}
		if got := collect(t, newRunOf(t), n); !slices.Equal(got, c.want) || in.passed != c.passed {
			t.Errorf("LIMIT %d OFFSET %d passes %q after %d rows of its input, want %q after %d", c.limit, c.offset, got, in.passed, c.want, c.passed)
		}
	}
	a, b := fixed(1, 2, 3), fixed(7, 8, 9)
	join := &plan.Join{Items: []plan.JoinItem{{Input: a}, {Input: b, Kind: syntax.JoinCross}}}
	if got, want := collect(t, newRunOf(t), &plan.Limit{Input: join, Limit: count(4)}), []string{"1,7/20", "1,8/20", "1,9/20", "2,7/20"}; !slices.Equal(got, want) || a.passed != 2 || b.passed != 4 {
		t.Errorf("LIMIT 4 over a join passes %q after %d and %d rows of its items, want %q after 2 and 4", got, a.passed, b.passed, want)
	}
	// A LEFT JOIN whose receiver stops at a joined row passes no row with
	// nothing after it.
	a, b = fixed(1, 2), fixed(7)
	left := &plan.Join{Items: []plan.JoinItem{{Input: a}, {Input: b, Kind: syntax.JoinLeft, None: []types.Value{types.Null()}}}}
	if got, want := collect(t, newRunOf(t), &plan.Limit{Input: left, Limit: count(1)}), []string{"1,7/20"}; !slices.Equal(got, want) || a.passed != 1 {
		t.Errorf("LIMIT 1 over a LEFT JOIN passes %q after %d rows of its first item, want %q after 1", got, a.passed, want)
	}
	failed := errors.New("the node failed")
	for _, n := range []plan.Node{
		&plan.Join{Items: []plan.JoinItem{{Input: fixed(1)}, {Input: &probe{rows: fixed(7).rows, err: failed}, Kind: syntax.JoinLeft, None: []types.Value{types.Null()}}}},
		&plan.Sort{Input: &probe{rows: fixed(7).rows, err: failed}},
		&plan.Filter{Input: &plan.Project{Input: &plan.Limit{Input: &probe{rows: fixed(7).rows, err: failed}}}},
	} {
		err := newRunOf(t).rows(n, &bind.Env{}, nil, func([]types.Value, int) (bool, error) { return true, nil })
		if !errors.Is(err, failed) {
			t.Errorf("the run of %T over a node that fails = %v, want the error of the node", n, err)
		}
	}
	refused := errors.New("the receiver failed")
	in := fixed(1, 2, 3)
	err := newRunOf(t).rows(&plan.Filter{Input: in}, &bind.Env{}, nil, func([]types.Value, int) (bool, error) { return true, refused })
	if !errors.Is(err, refused) || in.passed != 1 {
		t.Errorf("the run with a receiver that fails = %v after %d rows, want the error of the receiver after 1", err, in.passed)
	}
}

// A sort holds the rows of its input, and counts the size of each in the
// working memory of the statement. It passes each row as its input gave
// it, or with the values of its keys after it when it stores them, with the
// size of the row. A filter and the items of a SELECT pass the size of the
// row that they read. The rows over the limit of the working memory fail
// the statement.
func TestASortHoldsItsRowsAndCountsThem(t *testing.T) {
	keys := []bind.SortKey{{Value: slot(0), Desc: true}}
	for _, c := range []struct {
		store bool
		want  []string
	}{
		{false, []string{"4/10", "3/10", "1/10"}},
		{true, []string{"4,4/10", "3,3/10", "1,1/10"}},
	} {
		r := newRunOf(t)
		n := &plan.Sort{Input: fixed(3, 1, 4), Keys: keys, Store: c.store}
		if got := collect(t, r, n); !slices.Equal(got, c.want) || r.acct.Memory() != 30 {
			t.Errorf("the sort that stores its keys %t passes %q and holds %d bytes, want %q and 30", c.store, got, r.acct.Memory(), c.want)
		}
	}
	r := newRunOf(t)
	n := &plan.Project{Input: &plan.Filter{Input: &plan.Sort{Input: fixed(3, 1, 4), Keys: keys, Store: true}, Cond: nil}, Items: []*bind.Expr{slot(1), slot(0), slot(1)}}
	if got, want := collect(t, r, n), []string{"4,4,4/10", "3,3,3/10", "1,1,1/10"}; !slices.Equal(got, want) {
		t.Errorf("the items over the sort pass %q, want %q", got, want)
	}
	big := &probe{rows: fixed(1, 2, 3).rows, size: account.MemoryMax/2 + 1}
	err := newRunOf(t).rows(&plan.Sort{Input: big, Keys: keys}, &bind.Env{}, nil, func([]types.Value, int) (bool, error) { return true, nil })
	if e, ok := errors.AsType[*dberr.Error](err); !ok || e.Reason() != reasons.SizeLimitExceeded || big.passed != 2 {
		t.Errorf("the sort of rows over the limit = %v after %d rows, want SIZE_LIMIT_EXCEEDED at the row 2", err, big.passed)
	}
}

// The executor runs a subquery in a run of its own: the Env of the run has
// the row of the expression as the first of its outer frames, and the
// frames of the Env of the expression after it. Each call runs the nodes of
// the subquery again. The rows that the run holds count in the working
// memory of the statement until the run ends, also when it fails, so the
// runs for many rows hold the rows of one run. The run stops when its
// receiver takes no more row.
func TestTheExecutorRunsASubqueryForARowInARunOfItsOwn(t *testing.T) {
	inner := fixed(5, 6)
	inner.hold, inner.trace = 100, true
	// The node of the subquery 0 runs the subquery 1 for its left row,
	// which is nil: a subquery runs with no left row.
	outer := fixed(1, 2, 3)
	outer.hold, outer.query, outer.trace = 1000, &bind.Subquery{Index: 1}, true
	r := newRunOf(t, outer, inner)
	if err := r.acct.Hold(7); err != nil {
		t.Fatal(err)
	}
	far := &bind.Frame{Row: []types.Value{types.Int64Value(99)}}
	env := &bind.Env{Params: []types.Value{types.Int64Value(42)}, Work: r.acct, Outer: far, Queries: r}
	row := []types.Value{types.Int64Value(11)}
	for call := 1; call <= 3; call++ {
		var got []string
		var during int64
		err := r.Run(&bind.Subquery{Index: 0}, row, env, func(row []types.Value, _ int) (bool, error) {
			got = append(got, text(row))
			during = r.acct.Memory()
			return len(got) < 2, nil
		})
		if err != nil || !slices.Equal(got, []string{"1", "2"}) || outer.passed != 2*call {
			t.Fatalf("the call %d = %v with the rows %q after %d rows of the node, want the rows 1 and 2 after %d", call, err, got, outer.passed, 2*call)
		}
		// The run of the subquery 1 ended before the rows of the subquery
		// 0, and released its rows.
		if during != 1007 || r.acct.Memory() != 7 {
			t.Errorf("the statement holds %d bytes in the call %d and %d after it, want 1007 and 7", during, call, r.acct.Memory())
		}
	}
	if outer.starts != 3 || inner.starts != 3 {
		t.Errorf("the nodes of the subqueries ran %d and %d times, want 3 each", outer.starts, inner.starts)
	}
	e := outer.envs[0]
	if e == env || e.Outer == nil || text(e.Outer.Row) != "11" || e.Outer.Outer != far || e.Params[0].AsInt64() != 42 || e.Work != env.Work || e.Queries == bind.QueryRunner(r) || outer.lefts[0] != nil {
		t.Errorf("the Env of the run is %+v, want the row 11, then the frames of the Env of the expression, and its parameters and its account of the work", e)
	}
	// The run of the subquery 1 has the left row of the node that ran it as
	// its first frame, and then the frames of the run around it.
	if in := inner.envs[0]; in.Outer == nil || in.Outer.Row != nil || in.Outer.Outer != e.Outer {
		t.Errorf("the Env of the run inside a run has the frames %+v, want the frames of the run around it after its own", in.Outer)
	}
	failed := errors.New("the receiver failed")
	if err := r.Run(&bind.Subquery{Index: 0}, row, env, func([]types.Value, int) (bool, error) { return false, failed }); !errors.Is(err, failed) || r.acct.Memory() != 7 {
		t.Errorf("the run with a receiver that fails = %v, and the statement holds %d bytes; want the error, and 7", err, r.acct.Memory())
	}
	// A run over the limit of the working memory fails, and the statement
	// then holds what it held before the run.
	outer.hold = account.MemoryMax
	err := r.Run(&bind.Subquery{Index: 0}, row, env, func([]types.Value, int) (bool, error) { return true, nil })
	if e, ok := errors.AsType[*dberr.Error](err); !ok || e.Reason() != reasons.SizeLimitExceeded || r.acct.Memory() != 7 {
		t.Errorf("the run over the limit = %v, and the statement holds %d bytes; want SIZE_LIMIT_EXCEEDED, and 7", err, r.acct.Memory())
	}
}
