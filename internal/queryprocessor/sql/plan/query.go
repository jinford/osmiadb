package plan

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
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
// order. They are when rows is the node of a FROM whose first item is a scan
// of a table by its primary key, and each item of order reads a column of
// the primary key of that table, in the order of the key from the first
// column, ascending. A scan by the primary key gives the rows in the order
// of the key, and a join keeps the order of the rows of its first item.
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
	t := &s.Table
	pk := t.Def.PrimaryKey.Columns
	if len(order) > len(pk) || t.EveryTenant() || s.Range.Key.Kind != access.PrimaryKey {
		return false
	}
	for i, k := range order {
		pos, _ := t.Def.ColumnIndex(pk[i])
		if k.Desc || k.Value.Slot != pos {
			return false
		}
	}
	return true
}
