package querygen

import (
	"strconv"
	"strings"
)

// maxLevel is the deepest level of a subquery. The outermost query is at
// the level 0.
const maxLevel = 2

// scope is what the expressions of a clause read: the columns of the FROM
// items of a query level, and the scopes of the levels around it.
type scope struct {
	outer *scope
	level int
	cols  []ref
}

// ref is a column that an expression reads: its text and its type.
type ref struct {
	text string
	t    *typ
}

// fromItem is an item of FROM.
type fromItem struct {
	// join is "" for the first item, and the join of a later item: "JOIN",
	// "LEFT JOIN", or "CROSS JOIN".
	join string
	// source is the name of a table, the name of a query of WITH, or a call
	// of unnest.
	source, alias, on string
	// table is true for a table of the schema, whose column id is its
	// primary key.
	table bool
	// cols are the columns of the item, and visible is the number of the
	// columns of the level that its ON reads: the columns of the items up
	// to it.
	cols    []ref
	visible int
}

// item is an item of SELECT: an expression of the type t, named alias.
type item struct {
	text, alias string
	t           *typ
}

// selectCore is a SELECT without WITH and UNION.
type selectCore struct {
	// distinct is true for SELECT DISTINCT.
	distinct bool
	items    []item
	from     []fromItem
	where    string
	// groupBy holds the keys of GROUP BY.
	groupBy []string
	orderBy []string
	limit   string
	offset  string
	// sc is the scope of the WHERE and the items.
	sc *scope
}

// String returns the text of s.
func (s *selectCore) String() string {
	var b strings.Builder
	b.WriteString("SELECT ")
	if s.distinct {
		b.WriteString("DISTINCT ")
	}
	for i, it := range s.items {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(it.text + " AS " + it.alias)
	}
	b.WriteString(" FROM ")
	for i, f := range s.from {
		if i > 0 {
			b.WriteString(" " + f.join + " ")
		}
		b.WriteString(f.source + " AS " + f.alias)
		if f.on != "" {
			b.WriteString(" ON " + f.on)
		}
	}
	if s.where != "" {
		b.WriteString(" WHERE " + s.where)
	}
	if len(s.groupBy) > 0 {
		b.WriteString(" GROUP BY " + strings.Join(s.groupBy, ", "))
	}
	if len(s.orderBy) > 0 {
		b.WriteString(" ORDER BY " + strings.Join(s.orderBy, ", "))
	}
	if s.limit != "" {
		b.WriteString(" LIMIT " + s.limit)
	}
	if s.offset != "" {
		b.WriteString(" OFFSET " + s.offset)
	}
	return b.String()
}

// types returns the types of the items of s.
func (s *selectCore) types() []*typ {
	ts := make([]*typ, len(s.items))
	for i, it := range s.items {
		ts[i] = it.t
	}
	return ts
}

// tablesOnly reports whether each FROM item of s is a table.
func (s *selectCore) tablesOnly() bool {
	for _, f := range s.from {
		if !f.table {
			return false
		}
	}
	return true
}

// clone returns a copy of s whose FROM items change without changing s.
func (s *selectCore) clone() *selectCore {
	c := *s
	c.from = append([]fromItem(nil), s.from...)
	return &c
}

// withQuery is a query of WITH: its name, its text, and the types of its
// columns, c0, c1, and so on.
type withQuery struct {
	name, text string
	types      []*typ
}

// query is a query: its queries of WITH, and the SELECT parts that UNION
// joins.
type query struct {
	with  []*withQuery
	parts []*selectCore
	// all[i] is true when the UNION before parts[i+1] has ALL.
	all []bool
}

// String returns the text of q.
func (q *query) String() string {
	return withText(q.with) + q.body()
}

// body returns the text of q without its WITH.
func (q *query) body() string {
	var b strings.Builder
	for i, p := range q.parts {
		if i > 0 {
			b.WriteString(" UNION ")
			if q.all[i-1] {
				b.WriteString("ALL ")
			}
		}
		b.WriteString(p.String())
	}
	return b.String()
}

// withText returns the WITH of the queries ws, with a space after it, or ""
// when ws is empty.
func withText(ws []*withQuery) string {
	if len(ws) == 0 {
		return ""
	}
	defs := make([]string, len(ws))
	for i, w := range ws {
		defs[i] = w.name + " AS (" + w.text + ")"
	}
	return "WITH " + strings.Join(defs, ", ") + " "
}

// shape is what a generated SELECT must be.
type shape struct {
	// items are the number of the FROM items, from the first to the last.
	items [2]int
	// tables is true when each FROM item is a table of the schema.
	tables bool
	// types are the types of the items of SELECT, or nil for items of
	// random types.
	types []*typ
	// one is true when the SELECT returns at most one row: it reads tables
	// only, and has LIMIT 1 after an order by their keys.
	one bool
	// limit is true when the SELECT can have LIMIT and OFFSET after an
	// order by the keys of its tables.
	limit bool
}

// alias returns a new alias for a FROM item, with the prefix p.
func (g *Gen) alias(p string) string {
	g.names++
	return p + strconv.Itoa(g.names-1)
}

// core returns a SELECT of the shape sh at the level below outer, or at
// the level 0 when outer is nil.
func (g *Gen) core(outer *scope, sh shape) *selectCore {
	sc := &scope{outer: outer}
	if outer != nil {
		sc.level = outer.level + 1
	}
	s := &selectCore{sc: sc}
	n := sh.items[0] + g.r.IntN(sh.items[1]-sh.items[0]+1)
	// A query of WITH runs again where an item names it, and a subquery
	// that reads an outer row runs again for each row: an item of WITH is
	// in the outermost level, or alone in a subquery of the level 1, so that
	// the work of a query stays small.
	with := !sh.tables && !sh.one && (sc.level == 0 || sc.level == 1 && n == 1)
	for i := range n {
		s.from = append(s.from, g.fromItem(sc, i, sh.tables || sh.one, with))
	}
	if outer != nil && g.r.IntN(3) > 0 || outer == nil && g.r.IntN(2) == 0 {
		s.where = g.pred(sc, 2)
		// A condition on a key narrows the range of a read.
		if k, ok := g.keyCond(sc); ok && g.r.IntN(2) == 0 {
			s.where = and(k, s.where)
		}
	}
	types := sh.types
	if types == nil {
		for range 1 + g.r.IntN(3) {
			types = append(types, g.exprType(sc))
		}
	}
	for i, t := range types {
		s.items = append(s.items, item{text: g.expr(sc, t, 2), alias: "c" + strconv.Itoa(i), t: t})
	}
	switch {
	case sh.one:
		s.orderBy = g.keyOrder(s)
		s.limit = "1"
	case sh.limit && g.r.IntN(3) == 0 && s.tablesOnly():
		s.orderBy = g.keyOrder(s)
		s.limit = strconv.Itoa(g.r.IntN(4))
		if g.r.IntN(2) == 0 {
			s.offset = strconv.Itoa(g.r.IntN(3))
		}
	}
	return s
}

// keyOrder returns an ORDER BY of the keys of the tables of s, which reads
// only tables: no two rows of s have the same keys.
func (g *Gen) keyOrder(s *selectCore) []string {
	var keys []string
	for _, f := range s.from {
		k := f.alias + ".id"
		if g.r.IntN(3) == 0 {
			k += " DESC"
		}
		if g.r.IntN(4) == 0 {
			k += g.one(" NULLS FIRST", " NULLS LAST")
		}
		keys = append(keys, k)
	}
	return keys
}

// fromItem returns the FROM item i of the level of sc, and adds its
// columns to sc. A later item has a join, and its ON reads the columns of
// the items up to it. When tables is true, the item is a table. It names a
// query of WITH only when with is true.
func (g *Gen) fromItem(sc *scope, i int, tables, with bool) fromItem {
	var f fromItem
	switch n := g.r.IntN(10); {
	case tables || n < 6 || n < 8 && (len(g.withs) == 0 || !with):
		tb := pick(g, g.s.tables)
		f = fromItem{source: tb.name, alias: g.alias("a"), table: true}
		f.cols = append(f.cols, ref{f.alias + ".id", int64Type})
		for _, c := range tb.cols {
			f.cols = append(f.cols, ref{f.alias + "." + c.name, c.t})
		}
	case n < 8:
		w := pick(g, g.withs)
		f = fromItem{source: w.name, alias: g.alias("a")}
		for j, t := range w.types {
			f.cols = append(f.cols, ref{f.alias + ".c" + strconv.Itoa(j), t})
		}
	default:
		arr := g.one2(int64sType, stringsType)
		f = fromItem{source: "unnest(" + g.expr(sc, arr, 1) + ")", alias: g.alias("u")}
		f.cols = []ref{{f.alias, arr.elem}}
	}
	sc.cols = append(sc.cols, f.cols...)
	f.visible = len(sc.cols)
	if i == 0 {
		return f
	}
	switch n := g.r.IntN(10); {
	case n < 5:
		f.join = "JOIN"
	case n < 8:
		f.join = "LEFT JOIN"
	default:
		f.join = "CROSS JOIN"
		return f
	}
	f.on = g.joinOn(sc, f)
	return f
}

// joinOn returns the ON of the item f, whose columns are the last of sc: most
// often an equality of a column of f and a column of an item before it.
func (g *Gen) joinOn(sc *scope, f fromItem) string {
	before := sc.cols[:len(sc.cols)-len(f.cols)]
	if g.r.IntN(4) > 0 {
		for range 5 {
			c := pick(g, f.cols)
			var same []ref
			for _, b := range before {
				if b.t.base() == c.t.base() {
					same = append(same, b)
				}
			}
			if len(same) == 0 {
				continue
			}
			eq := c.text + " = " + pick(g, same).text
			if g.r.IntN(4) == 0 {
				eq = "(" + eq + ") AND (" + g.pred(sc, 1) + ")"
			}
			return eq
		}
	}
	return g.pred(sc, 1)
}

// subquery returns a SELECT of the shape sh in sc. When lifting, it
// records the SELECT if it reads no column of a level around it.
func (g *Gen) subquery(sc *scope, sh shape) string {
	saved, level := g.lowest, sc.level+1
	g.lowest = level
	sh.items = [2]int{1, maxLevel - sc.level}
	first := g.core(sc, sh)
	s := first.String()
	if !sh.one && first.limit == "" && g.r.IntN(5) == 0 {
		s += " UNION " + g.one("", "ALL ") + g.core(sc, shape{items: sh.items, types: first.types()}).String()
	}
	if g.lowest >= level && g.lifting {
		g.lifts = append(g.lifts, s)
	}
	g.lowest = min(saved, g.lowest)
	return s
}

// withQueries returns zero to two queries of WITH, each of which can read
// the queries before it.
func (g *Gen) withQueries() []*withQuery {
	var ws []*withQuery
	for i := range g.r.IntN(3) {
		if g.r.IntN(2) == 0 {
			break
		}
		g.withs = ws
		s := g.core(nil, shape{items: [2]int{1, 1}, limit: true})
		ws = append(ws, &withQuery{name: "w" + strconv.Itoa(i), text: s.String(), types: s.types()})
	}
	g.withs = ws
	return ws
}

// start begins a new query: its aliases, its queries of WITH, and its
// subqueries to lift.
func (g *Gen) start() []*withQuery {
	g.names, g.lifts, g.withs = 0, nil, nil
	return g.withQueries()
}

// top returns a query of one SELECT of the shape sh, with queries of WITH
// at times. It records the subqueries of the SELECT to lift.
func (g *Gen) top(sh shape) *query {
	q := &query{with: g.start()}
	g.lifting = true
	q.parts = []*selectCore{g.core(nil, sh)}
	g.lifting = false
	return q
}
