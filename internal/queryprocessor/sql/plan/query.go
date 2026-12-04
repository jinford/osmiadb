package plan

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
)

// query returns the node of the rows of the result of the bound query q.
//
// The steps of the clauses run in one of two orders. A query whose ORDER BY
// reads the rows that the items of the SELECT read sorts those rows, takes
// the rows of LIMIT and OFFSET, and evaluates the items last, in
// sortedSource. A query whose ORDER BY reads the rows of its result
// evaluates the items first, in part, then joins the parts of a UNION, and
// sorts the rows of the result, in sortedResult.
func query(q *bind.Query) Node {
	if q.OrderByResult {
		return sortedResult(union(part(q), q), q)
	}
	return sortedSource(grouped(from(q), q), q)
}

// part returns the node of the rows of the result of the SELECT part q,
// before the clauses of its query after the parts: the values of the items
// for each row that they read, after DISTINCT.
func part(q *bind.Query) Node {
	return distinct(&Project{Input: grouped(from(q), q), Items: q.Items}, q)
}

// sortedResult returns the node of the rows of the result of q, from the
// node rows of the rows of its result before ORDER BY: it sorts them by
// ORDER BY, whose expressions read those rows, and takes the rows of LIMIT
// and OFFSET.
func sortedResult(rows Node, q *bind.Query) Node {
	n := rows
	if len(q.Order) > 0 {
		n = &Sort{Input: n, Keys: q.Order}
	}
	return limited(n, q)
}

// sortedSource returns the node of the rows of the result of q, from the
// node rows of the rows that the items of the SELECT read: it sorts them by
// ORDER BY, takes the rows of LIMIT and OFFSET, and evaluates the items.
//
// The items are evaluated last, for the rows of the result alone. An item
// that is an item of ORDER BY too takes the value by which the sort placed
// the row, so that it is evaluated once for the row: an item such as
// uuidv7() gives another value at each evaluation.
func sortedSource(rows Node, q *bind.Query) Node {
	items := q.Items
	n := rows
	if len(q.Order) > 0 && !inKeyOrder(q.Order, rows) {
		sort := &Sort{Input: n, Keys: q.Order}
		items = make([]*bind.Expr, len(q.Items))
		width := rows.Width()
		for j, x := range q.Items {
			items[j] = x
			for k, key := range q.Order {
				if key.Value == x {
					items[j], sort.Store = x.Stored(width+k), true
					break
				}
			}
		}
		n = sort
	}
	return &Project{Input: limited(n, q), Items: items}
}

// limited returns the node of the rows of n that LIMIT and OFFSET of q
// take. It is n for a query with neither.
func limited(n Node, q *bind.Query) Node {
	if q.Limit == nil && q.Offset == nil {
		return n
	}
	return &Limit{Input: n, Limit: q.Limit, Offset: q.Offset}
}

// inKeyOrder reports whether the rows of the node rows are in the order
// order. They are when rows is the node of a FROM whose first item is a
// scan of a table, and the items of order read the columns of that table
// in the order in which the scan gives its rows, with the direction of the
// key, and NULL where the key has it: after every value in ascending order,
// and before every value in descending order. A join keeps the order of
// the rows of its first item.
//
// A column that a condition of the ranges of the scan fixes to one value
// orders no row: the statement checks its conditions on each row that it
// reads, so each row of the query has that value. So an item of order that
// reads such a column holds for any order of the rows, and the order of the
// scan goes on with its next column.
func inKeyOrder(order []bind.SortKey, rows Node) bool {
	if f, ok := rows.(*Filter); ok {
		rows = f.Input
	}
	if j, ok := rows.(*Join); ok {
		rows = j.Items[0].Input
	}
	s, ok := rows.(*Scan)
	if !ok {
		return false
	}
	cols, one := s.keyOrder()
	next := 0
	for _, k := range order {
		pos := k.Value.Slot
		if pos >= 0 && pos < len(one) && one[pos] {
			continue
		}
		for next < len(cols) && one[cols[next].pos] {
			next++
		}
		if next == len(cols) {
			return false
		}
		c := cols[next]
		if pos != c.pos || k.Desc != c.desc || k.NullsFirst != c.desc && s.Table.Def.Columns[pos].Type.Nullable() {
			return false
		}
		next++
	}
	return true
}
