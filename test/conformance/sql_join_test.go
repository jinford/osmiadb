package conformance

import (
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
)

// The tables of the tests of this file: the orders, the lines of each
// order, and the price of each sku. The order 3 has no line, the line of
// the order 9 has no order, and the sku cap has no price.
const (
	createOrders = "CREATE TABLE orders (id INT64, customer STRING, PRIMARY KEY (id))"
	createLines  = `CREATE TABLE lines (order_id INT64, n INT64, sku STRING, tags Array(STRING),
		attrs Map(STRING, INT64), note Nullable(STRING), PRIMARY KEY (order_id, n))`
	createSkus   = "CREATE TABLE skus (sku STRING, price INT64, PRIMARY KEY (sku))"
	insertOrders = "INSERT INTO orders VALUES (1, 'ann'), (2, 'bob'), (3, 'cat')"
	insertLines  = `INSERT INTO lines VALUES
		(1, 1, 'pen', ARRAY['a'], MAP['k' => 1], NULL),
		(1, 2, 'ink', ARRAY[], MAP[], 'x'),
		(2, 1, 'pen', ARRAY['b', 'c'], MAP[], NULL),
		(9, 1, 'cap', ARRAY[], MAP[], NULL)`
	insertSkus = "INSERT INTO skus VALUES ('pen', 3), ('ink', 5)"
)

// joinTables creates the tables of this file with their rows.
func joinTables(t *testing.T, cl *client) {
	t.Helper()
	cl.batch(t, sqlStep(createOrders), sqlStep(createLines), sqlStep(createSkus),
		sqlStep(insertOrders), sqlStep(insertLines), sqlStep(insertSkus))
}

// cols returns the columns whose names and types are the pairs of nt: a
// name, and then its type.
func cols(nt ...string) []*osmiav1.Column {
	out := make([]*osmiav1.Column, 0, len(nt)/2)
	for i := 0; i < len(nt); i += 2 {
		out = append(out, &osmiav1.Column{Name: nt[i], Type: nt[i+1]})
	}
	return out
}

// INNER JOIN, LEFT JOIN, and CROSS JOIN join the tables in the order of the
// statement. JOIN alone is INNER JOIN, and LEFT OUTER JOIN is LEFT JOIN. A
// row joins when ON is TRUE for it. A row of the left side of a LEFT JOIN
// that joins no row has NULL in the columns of the right table, and the
// empty value in a column of an Array or of a Map, which has no NULL: the
// columns of the right table have the types of values that can have
// nothing. A name in front of a column names the table, by the name that AS
// gives, or by its own name, and '*' gives the columns of every table. The
// clauses after FROM read the columns of every table.
func TestAJoinJoinsTheTablesInTheOrderOfTheStatement(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			joinTables(t, cl)
			i, str, null := int64Value, stringValue, nullValue()
			idN := cols("id", "INT64", "n", "INT64")
			idNone := cols("id", "INT64", "n", "Nullable(INT64)")
			inner := []*osmiav1.Row{values(i(1), i(1)), values(i(1), i(2)), values(i(2), i(1))}
			left := append(inner[:3:3], values(i(3), null))
			for _, q := range []struct {
				sql     string
				params  []*osmiav1.Value
				columns []*osmiav1.Column
				want    []*osmiav1.Row
				ordered bool
			}{
				{sql: "SELECT o.id, l.n FROM orders AS o JOIN lines AS l ON l.order_id = o.id ORDER BY o.id, l.n", columns: idN, want: inner, ordered: true},
				{sql: "SELECT o.id, l.n FROM orders AS o INNER JOIN lines AS l ON o.id = l.order_id", columns: idN, want: inner},
				{sql: "SELECT id, n FROM orders JOIN lines ON order_id = id", columns: idN, want: inner},
				{sql: "SELECT orders.id, public.lines.n FROM orders JOIN public.lines ON public.lines.order_id = orders.id", columns: idN, want: inner},
				{sql: "SELECT o.id, l.n FROM orders AS o LEFT JOIN lines AS l ON l.order_id = o.id ORDER BY o.id, l.n", columns: idNone, want: left, ordered: true},
				{sql: "SELECT o.id, l.n FROM orders AS o LEFT OUTER JOIN lines AS l ON l.order_id = o.id", columns: idNone, want: left},
				{sql: "SELECT o.id, l.n FROM orders AS o left outer join lines AS l ON l.order_id = o.id", columns: idNone, want: left},
				{
					sql:     "SELECT o.id, p.id FROM orders AS o CROSS JOIN orders AS p WHERE o.id < p.id ORDER BY o.id, p.id",
					columns: cols("id", "INT64", "id", "INT64"),
					want:    []*osmiav1.Row{values(i(1), i(2)), values(i(1), i(3)), values(i(2), i(3))},
					ordered: true,
				},
				{
					sql:     "SELECT o.id FROM orders AS o CROSS JOIN skus AS s CROSS JOIN skus AS u",
					columns: cols("id", "INT64"),
					want:    []*osmiav1.Row{values(i(1)), values(i(1)), values(i(1)), values(i(1)), values(i(2)), values(i(2)), values(i(2)), values(i(2)), values(i(3)), values(i(3)), values(i(3)), values(i(3))},
				},
				// The columns of the right table of a LEFT JOIN, in a row
				// that joins no row and in a row that joins one.
				{
					sql:     "SELECT o.id, l.sku, l.tags, l.attrs, l.note FROM orders AS o LEFT JOIN lines AS l ON l.order_id = o.id AND l.n = 1 ORDER BY o.id",
					columns: cols("id", "INT64", "sku", "Nullable(STRING)", "tags", "Array(STRING)", "attrs", "Map(STRING, INT64)", "note", "Nullable(STRING)"),
					want: []*osmiav1.Row{
						values(i(1), str("pen"), arrayValue(str("a")), mapValue(str("k"), i(1)), null),
						values(i(2), str("pen"), arrayValue(str("b"), str("c")), mapValue(), null),
						values(i(3), null, arrayValue(), mapValue(), null),
					},
					ordered: true,
				},
				// Three tables. The row of a LEFT JOIN with nothing joins no
				// row of an INNER JOIN after it, and stays in a LEFT JOIN
				// after it.
				{
					sql:     "SELECT o.customer, l.n, s.price FROM orders AS o JOIN lines AS l ON l.order_id = o.id JOIN skus AS s ON s.sku = l.sku ORDER BY o.id, l.n",
					columns: cols("customer", "STRING", "n", "INT64", "price", "INT64"),
					want:    []*osmiav1.Row{values(str("ann"), i(1), i(3)), values(str("ann"), i(2), i(5)), values(str("bob"), i(1), i(3))},
					ordered: true,
				},
				{
					sql:     "SELECT o.id, s.price FROM orders AS o LEFT JOIN lines AS l ON l.order_id = o.id JOIN skus AS s ON s.sku = l.sku",
					columns: cols("id", "INT64", "price", "INT64"),
					want:    []*osmiav1.Row{values(i(1), i(3)), values(i(1), i(5)), values(i(2), i(3))},
				},
				{
					sql:     "SELECT o.id, l.n, s.price FROM orders AS o LEFT JOIN lines AS l ON l.order_id = o.id LEFT JOIN skus AS s ON s.sku = l.sku ORDER BY o.id, l.n",
					columns: cols("id", "INT64", "n", "Nullable(INT64)", "price", "Nullable(INT64)"),
					want:    []*osmiav1.Row{values(i(1), i(1), i(3)), values(i(1), i(2), i(5)), values(i(2), i(1), i(3)), values(i(3), null, null)},
					ordered: true,
				},
				{
					sql:     "SELECT l.order_id, s.price FROM lines AS l LEFT JOIN skus AS s ON s.sku = l.sku WHERE s.price IS NULL",
					columns: cols("order_id", "INT64", "price", "Nullable(INT64)"),
					want:    []*osmiav1.Row{values(i(9), null)},
				},
				// ON is any condition: it reads the tables up to its own, and
				// parameters. A row joins only when it is TRUE.
				{sql: "SELECT o.id, l.n FROM orders AS o JOIN lines AS l ON l.order_id = o.id AND l.n = ?", params: []*osmiav1.Value{i(2)}, columns: idN, want: inner[1:2]},
				{sql: "SELECT o.id, l.n FROM orders AS o JOIN lines AS l ON l.n > o.id AND l.order_id < 9", columns: idN, want: []*osmiav1.Row{values(i(1), i(2))}},
				{sql: "SELECT o.id, l.n FROM orders AS o JOIN lines AS l ON l.note = 'x' AND o.id = 3", columns: idN, want: []*osmiav1.Row{values(i(3), i(2))}},
				{sql: "SELECT o.id, l.n FROM orders AS o JOIN lines AS l ON NULL", columns: idN, want: nil},
				{sql: "SELECT o.id, l.n FROM orders AS o LEFT JOIN lines AS l ON FALSE", columns: idNone, want: []*osmiav1.Row{values(i(1), null), values(i(2), null), values(i(3), null)}},
				{sql: "SELECT o.id, l.n FROM orders AS o LEFT JOIN lines AS l ON l.order_id = o.id WHERE l.n = 2", columns: idNone, want: inner[1:2]},
				{sql: "SELECT o.id, l.n FROM orders AS o LEFT JOIN lines AS l ON l.order_id = o.id WHERE l.n IS NULL", columns: idNone, want: left[3:]},
				{sql: "SELECT o.id, l.n FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE o.id = ? AND l.n >= 2", params: []*osmiav1.Value{i(1)}, columns: idN, want: inner[1:2]},
				{sql: "SELECT o.id, l.n FROM orders AS o JOIN lines AS l ON l.order_id = o.id AND l.n BETWEEN o.id AND o.id + 1", columns: idN, want: inner[:2]},
				// '*' and <name>.* give the columns in the order of FROM.
				{
					sql:     "SELECT * FROM orders AS o JOIN skus AS s ON s.price = o.id + 2",
					columns: cols("id", "INT64", "customer", "STRING", "sku", "STRING", "price", "INT64"),
					want:    []*osmiav1.Row{values(i(1), str("ann"), str("pen"), i(3)), values(i(3), str("cat"), str("ink"), i(5))},
				},
				{
					sql:     "SELECT s.*, o.id FROM orders AS o LEFT JOIN skus AS s ON s.price = o.id + 2 ORDER BY o.id",
					columns: cols("sku", "Nullable(STRING)", "price", "Nullable(INT64)", "id", "INT64"),
					want:    []*osmiav1.Row{values(str("pen"), i(3), i(1)), values(null, null, i(2)), values(str("ink"), i(5), i(3))},
					ordered: true,
				},
				// ORDER BY, LIMIT, and OFFSET take the rows after the join.
				{sql: "SELECT o.id, l.n FROM orders AS o JOIN lines AS l ON l.order_id = o.id ORDER BY o.id DESC, l.n DESC LIMIT 2", columns: idN, want: []*osmiav1.Row{values(i(2), i(1)), values(i(1), i(2))}, ordered: true},
				{sql: "SELECT o.id, l.n FROM orders AS o JOIN lines AS l ON l.order_id = o.id ORDER BY l.n, o.id LIMIT 2 OFFSET 1", columns: idN, want: []*osmiav1.Row{values(i(2), i(1)), values(i(1), i(2))}, ordered: true},
				{sql: "SELECT o.id, l.n AS line FROM orders AS o LEFT JOIN lines AS l ON l.order_id = o.id ORDER BY line NULLS FIRST, o.id LIMIT 3", columns: cols("id", "INT64", "line", "Nullable(INT64)"), want: []*osmiav1.Row{values(i(3), null), values(i(1), i(1)), values(i(2), i(1))}, ordered: true},
				{sql: "SELECT o.id FROM orders AS o JOIN lines AS l ON l.order_id = o.id ORDER BY o.id LIMIT 1 OFFSET 2", columns: cols("id", "INT64"), want: []*osmiav1.Row{values(i(2))}, ordered: true},
			} {
				cl.checkBoth(t, q.sql, q.params, q.columns, q.want, q.ordered)
			}
			// LIMIT without ORDER BY returns some rows of the join.
			if r := cl.batch(t, sqlStep("SELECT o.id FROM orders AS o CROSS JOIN lines AS l LIMIT 5"))[0]; r.GetCount() != 5 {
				t.Errorf("the join with LIMIT 5 has the count %d, want 5", r.GetCount())
			}
			// UPDATE and DELETE of a batch change what a join after them
			// in the batch reads.
			res := cl.batch(t,
				sqlStep("INSERT INTO lines VALUES (3, 1, 'ink', ARRAY[], MAP[], NULL)"),
				sqlStep("DELETE FROM orders WHERE id = 1"),
				sqlStep("SELECT o.id, l.n FROM orders AS o JOIN lines AS l ON l.order_id = o.id ORDER BY o.id"))
			checkResult(t, "the join after the writes of its batch", res[2], idN, []*osmiav1.Row{values(i(2), i(1)), values(i(3), i(1))}, true)
		},
	})
}

// The expressions of the other clauses are not evaluated for a row that ON
// or WHERE removes: an item of the SELECT and WHERE do not fail on a row
// that ON removes, and WHERE reads a row only after the join. A term of
// WHERE is not evaluated for a row for which a term before it is FALSE,
// whichever tables the two terms read. An error of ON on a row fails the
// statement, and the failed batch writes nothing. A condition that narrows
// the range of a joined table fails only where the order of AND reaches
// it, as in a statement on one table.
func TestTheClausesOfAJoinAreEvaluatedOnlyForTheRowsThatItKeeps(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			joinTables(t, cl)
			i := int64Value
			one := cols("v", "INT64")
			const overflow = "9223372036854775807"
			for _, q := range []struct {
				sql  string
				want []*osmiav1.Row
			}{
				// The lines with n = 1 and the order 3 fail the items and
				// WHERE, and ON removes them.
				{"SELECT 10 / (l.n - 1) AS v FROM orders AS o JOIN lines AS l ON l.order_id = o.id AND l.n != 1", []*osmiav1.Row{values(i(10))}},
				{"SELECT 10 / (l.n - 1) AS v FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE l.n != 1", []*osmiav1.Row{values(i(10))}},
				{"SELECT o.id AS v FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE 6 / (o.id - 3) < 0", []*osmiav1.Row{values(i(1)), values(i(1)), values(i(2))}},
				{"SELECT o.id AS v FROM orders AS o LEFT JOIN lines AS l ON l.order_id = o.id AND 6 / (o.id - 3) < 0 WHERE o.id < 3", []*osmiav1.Row{values(i(1)), values(i(1)), values(i(2))}},
				// A term of WHERE guards the terms after it, whichever
				// tables the terms read: the second term fails for the
				// order 3, for the lines with n = 1, and for the order 2,
				// whose one line has n = 1.
				{"SELECT o.id AS v FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE o.id <> 3 AND 6 / (o.id - 3) < 0", []*osmiav1.Row{values(i(1)), values(i(1)), values(i(2))}},
				{"SELECT o.id AS v FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE l.n <> 1 AND 10 / (l.n - 1) > o.id", []*osmiav1.Row{values(i(1))}},
				{"SELECT o.id AS v FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE l.n <> 1 AND 10 / (o.id - 2) < 0", []*osmiav1.Row{values(i(1))}},
				{"SELECT o.id AS v FROM orders AS o JOIN lines AS l ON l.order_id = o.id JOIN skus AS s ON s.sku = l.sku WHERE o.id <> 2 AND s.price > 3 AND 10 / (o.id - 2) < 0", []*osmiav1.Row{values(i(1))}},
				// The value of the range of lines overflows for each order,
				// and a term before it is FALSE.
				{"SELECT o.id AS v FROM orders AS o JOIN lines AS l ON FALSE AND l.order_id = o.id + " + overflow, nil},
				{"SELECT o.id AS v FROM orders AS o JOIN lines AS l ON l.sku = 'none' AND l.order_id = o.id + " + overflow, nil},
				{"SELECT o.id AS v FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE l.sku = 'none' AND l.n > o.id + " + overflow, nil},
			} {
				cl.checkBoth(t, q.sql, nil, one, q.want, false)
			}
			byZero := failure{code: connect.CodeOutOfRange, reason: "DIVISION_BY_ZERO"}
			outOfRange := failure{code: connect.CodeOutOfRange, reason: "VALUE_OUT_OF_RANGE"}
			for _, q := range []struct {
				sql  string
				want failure
			}{
				{"SELECT o.id FROM orders AS o JOIN lines AS l ON l.order_id = o.id AND 10 / (l.n - 1) > 0", byZero},
				{"SELECT o.id FROM orders AS o LEFT JOIN lines AS l ON 6 / (o.id - 3) < 0", byZero},
				{"SELECT 10 / (l.n - 1) FROM orders AS o JOIN lines AS l ON l.order_id = o.id", byZero},
				// The order 2 has a line, and the term decides its row.
				{"SELECT o.id FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE 10 / (o.id - 2) < 0", byZero},
				{"SELECT o.id FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE 10 / (o.id - 2) < 0 AND l.n <> 1", byZero},
				{"SELECT o.id FROM orders AS o JOIN lines AS l ON l.order_id = o.id + " + overflow, outOfRange},
				{"SELECT o.id FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE l.n > o.id + " + overflow, outOfRange},
			} {
				cl.fails(t, q.want, sqlStep("DELETE FROM skus"), sqlStep(q.sql))
			}
			cl.checkBoth(t, "SELECT sku FROM skus", nil, cols("sku", "STRING"), []*osmiav1.Row{values(stringValue("pen")), values(stringValue("ink"))}, false)
		},
	})
}

// selfJoin returns a FROM that joins the table orders n times, by its id:
// the items a0 to a<n-1>.
func selfJoin(n int) string {
	var b strings.Builder
	b.WriteString("FROM orders AS a0")
	for i := 1; i < n; i++ {
		fmt.Fprintf(&b, " JOIN orders AS a%d ON a%d.id = a%d.id", i, i, i-1)
	}
	return b.String()
}

// An item of FROM is a level of the nesting of a statement: a join of 1000
// tables runs, and a join of 1001 fails with INVALID_VALUE. Everything that
// a query holds is inside every item of its FROM, in each clause: a pair of
// parentheses, and a query inside the query with the items of its own
// FROM, count on top of the items. A query with UNION counts by its SELECT
// with the most items.
func TestAnItemOfFromIsALevelOfTheNestingOfAStatement(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			joinTables(t, cl)
			const limit = statementMaxDepth
			one := cols("v", "INT64")
			orders := []*osmiav1.Row{values(int64Value(1)), values(int64Value(2)), values(int64Value(3))}
			// build returns a statement with n levels of nesting.
			for _, q := range []struct {
				name  string
				build func(n int) string
				// rows is true when the server runs the statement at
				// the limit, and returns the id of each order.
				rows bool
			}{
				{"the items of FROM", func(n int) string { return "SELECT a0.id AS v " + selfJoin(n) }, true},
				{"an item of the SELECT in parentheses", func(n int) string { return "SELECT (a0.id) AS v " + selfJoin(n-1) }, true},
				{"ON in parentheses", func(n int) string {
					return "SELECT a0.id AS v " + selfJoin(n-4) + " JOIN orders AS b ON ((b.id = a0.id)) CROSS JOIN skus AS s WHERE s.sku = 'pen'"
				}, true},
				{"WHERE in parentheses", func(n int) string { return "SELECT a0.id AS v " + selfJoin(n-2) + " WHERE ((a0.id > 0))" }, true},
				{"ORDER BY and LIMIT in parentheses", func(n int) string {
					return "SELECT a0.id AS v " + selfJoin(n-2) + " ORDER BY ((a0.id)) LIMIT (3)"
				}, true},
				{"a query in WHERE", func(n int) string {
					return "SELECT id AS v FROM orders WHERE id IN (SELECT a0.id " + selfJoin(n-2) + ")"
				}, false},
				{"a query in an item of the SELECT", func(n int) string {
					return "SELECT (SELECT a0.id " + selfJoin(n-3) + ") AS v FROM orders AS o CROSS JOIN skus AS s"
				}, false},
				{"a query in a query in ON", func(n int) string {
					return "SELECT o.id AS v FROM orders AS o JOIN skus AS s ON EXISTS (SELECT 1 FROM lines AS l CROSS JOIN skus AS t WHERE EXISTS (SELECT 1 " + selfJoin(n-6) + "))"
				}, false},
				// The SELECT with the most items has n-1, and the
				// parentheses of the other SELECT are inside them.
				{"UNION", func(n int) string {
					return "SELECT a0.id AS v " + selfJoin(n-1) + " UNION SELECT (a0.id) AS v " + selfJoin(2)
				}, false},
			} {
				at, over := q.build(limit), q.build(limit+1)
				if q.rows {
					cl.checkBoth(t, at, nil, one, orders, false)
				} else if got := cl.executeTx(t, sqlBatch(at)); got.reason == "INVALID_VALUE" {
					// The parser counts the levels before the server
					// runs the statement, so a statement at the limit
					// gets no INVALID_VALUE, whether or not the server
					// runs the rest of it.
					t.Errorf("%s: ExecuteTx of a statement that nests %d levels = %v, want no INVALID_VALUE", q.name, limit, got)
				}
				if got := cl.executeTx(t, sqlBatch(over)); got.code != connect.CodeInvalidArgument || got.reason != "INVALID_VALUE" {
					t.Errorf("%s: ExecuteTx of a statement that nests %d levels = %v, want INVALID_ARGUMENT with INVALID_VALUE", q.name, limit+1, got)
				}
				if got, _ := cl.query(t, &osmiav1.QueryRequest{Sql: over}); got.code != connect.CodeInvalidArgument || got.reason != "INVALID_VALUE" {
					t.Errorf("%s: Query that nests %d levels = %v, want INVALID_ARGUMENT with INVALID_VALUE", q.name, limit+1, got)
				}
			}
		},
	})
}

// RIGHT JOIN and FULL JOIN are no statements, and fail with SQL_SYNTAX. So
// does an INNER JOIN or a LEFT JOIN with no ON, and a CROSS JOIN with one.
// A table or a column that the statement names, and that is not there,
// fails with OBJECT_NOT_FOUND, and an ON that is no condition with
// TYPE_MISMATCH.
func TestAJoinThatIsNoStatementFails(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			joinTables(t, cl)
			syntax := func(offset string) failure {
				return failure{code: connect.CodeInvalidArgument, reason: "SQL_SYNTAX", metadata: map[string]string{"sqlOffset": offset}}
			}
			missing := func(kind, name string) failure {
				return failure{code: connect.CodeNotFound, reason: "OBJECT_NOT_FOUND", metadata: map[string]string{"objectType": kind, "objectName": name}}
			}
			mismatch := func(offset string) failure {
				return failure{code: connect.CodeInvalidArgument, reason: "TYPE_MISMATCH", metadata: map[string]string{"sqlOffset": offset}}
			}
			for _, q := range []struct {
				sql  string
				want failure
			}{
				{"SELECT o.id FROM orders AS o RIGHT JOIN lines AS l ON l.order_id = o.id", syntax("29")},
				{"SELECT o.id FROM orders AS o RIGHT OUTER JOIN lines AS l ON l.order_id = o.id", syntax("29")},
				{"SELECT o.id FROM orders AS o FULL JOIN lines AS l ON l.order_id = o.id", syntax("29")},
				{"SELECT o.id FROM orders AS o FULL OUTER JOIN lines AS l ON l.order_id = o.id", syntax("29")},
				{"SELECT o.id FROM orders AS o INNER OUTER JOIN lines AS l ON l.order_id = o.id", syntax("35")},
				{"SELECT o.id FROM orders AS o CROSS OUTER JOIN lines AS l", syntax("35")},
				{"SELECT o.id FROM orders AS o JOIN lines AS l", syntax("44")},
				{"SELECT o.id FROM orders AS o LEFT JOIN lines AS l", syntax("49")},
				{"SELECT o.id FROM orders AS o CROSS JOIN lines AS l ON l.order_id = o.id", syntax("51")},
				{"SELECT o.id FROM orders AS o JOIN nothing AS l ON TRUE", missing("table", "public.nothing")},
				{"SELECT o.id FROM orders AS o JOIN lines AS l ON l.nothing = o.id", missing("column", "l.nothing")},
				{"SELECT o.id FROM orders AS o JOIN lines AS l ON l.n", mismatch("48")},
				{"SELECT o.id FROM orders AS o JOIN lines AS l ON l.sku = o.id", mismatch("54")},
			} {
				cl.fails(t, q.want, sqlStep(q.sql))
			}
		},
	})
}

// A join reads each table in the range that its conditions narrow, and a
// batch conflicts when a later commit wrote into such a range. The range of
// a joined table comes from the terms of its ON and of WHERE that compare a
// column of its primary key with the row of the tables before it: a write
// of a line of an order that the join read conflicts, and a write of a
// line of another order does not. The right table of a LEFT JOIN takes the
// terms of its ON alone, so WHERE does not narrow its range.
func TestAJoinConflictsOnTheRangesThatItsConditionsNarrow(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          batchOnly("it holds a batch at a point of the path of a batch, and counts the metrics of BATCH_TX"),
		run: func(t *testing.T, c combination) {
			s, control := startControlledIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			if got := cl.executeTx(t, sqlBatch(
				"CREATE TABLE orders (id INT64, PRIMARY KEY (id))",
				"CREATE TABLE lines (order_id INT64, n INT64, PRIMARY KEY (order_id, n))",
				"CREATE TABLE log (id INT64, PRIMARY KEY (id))",
				"INSERT INTO orders VALUES (1), (2)",
				"INSERT INTO lines VALUES (1, 1), (2, 1), (5, 1)",
			)); got.code != 0 {
				t.Fatalf("the batch that creates the tables = %v, want its results", got)
			}
			const (
				byRow   = "SELECT l.order_id * 10 + l.n FROM orders AS o JOIN lines AS l ON l.order_id = o.id"
				byWhere = "SELECT l.order_id * 10 + l.n FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE o.id = 1"
				byBoth  = "SELECT l.order_id * 10 + l.n FROM orders AS o JOIN lines AS l ON l.order_id = o.id WHERE l.n >= 3 AND o.id = 1"
				byOn    = "SELECT l.order_id * 10 + l.n FROM orders AS o LEFT JOIN lines AS l ON l.order_id = o.id WHERE l.n = 1 AND o.id = 1"
			)
			want := batchTxCounts(t, s)
			log := int64(0)
			for _, cc := range []conflictCase{
				{
					name:     "a join, and an insert of a line of an order that it read",
					a:        sqlBatch(byRow),
					b:        sqlBatch("INSERT INTO lines VALUES (2, 2)"),
					conflict: true,
					check:    wantSelect(11, 21, 22),
				},
				{
					name:  "a join, and an insert of a line of an order that the table of the orders does not have",
					a:     sqlBatch(byRow),
					b:     sqlBatch("INSERT INTO lines VALUES (5, 2)"),
					check: wantSelect(11, 21, 22),
				},
				{
					name:     "a join, and an insert of an order",
					a:        sqlBatch(byRow),
					b:        sqlBatch("INSERT INTO orders VALUES (5)"),
					conflict: true,
					check:    wantSelect(11, 21, 22, 51, 52),
				},
				{
					name:     "a join of one order, and an insert of a line of the order",
					a:        sqlBatch(byWhere),
					b:        sqlBatch("INSERT INTO lines VALUES (1, 2)"),
					conflict: true,
					check:    wantSelect(11, 12),
				},
				{
					name:  "a join of one order, and an insert of a line of another order",
					a:     sqlBatch(byWhere),
					b:     sqlBatch("INSERT INTO lines VALUES (2, 3)"),
					check: wantSelect(11, 12),
				},
				{
					name:  "a join of one order, and an insert of another order",
					a:     sqlBatch(byWhere),
					b:     sqlBatch("INSERT INTO orders VALUES (7)"),
					check: wantSelect(11, 12),
				},
				{
					name:  "a join of the lines of one order from the line 3, and a delete of a line before it",
					a:     sqlBatch(byBoth),
					b:     sqlBatch("DELETE FROM lines WHERE order_id = 1 AND n = 2"),
					check: wantSelect(),
				},
				{
					name:     "a join of the lines of one order from the line 3, and an insert of the line 4",
					a:        sqlBatch(byBoth),
					b:        sqlBatch("INSERT INTO lines VALUES (1, 4)"),
					conflict: true,
					check:    wantSelect(14),
				},
				{
					name:     "a LEFT JOIN of one order whose WHERE names a line, and an insert of another line of the order",
					a:        sqlBatch(byOn),
					b:        sqlBatch("INSERT INTO lines VALUES (1, 9)"),
					conflict: true,
					check:    wantSelect(11),
				},
				{
					name:  "a LEFT JOIN of one order, and an insert of a line of another order",
					a:     sqlBatch(byOn),
					b:     sqlBatch("INSERT INTO lines VALUES (2, 9)"),
					check: wantSelect(11),
				},
			} {
				// Batch A writes a row of its own, so that its commit checks
				// its reads.
				log++
				cc.a.Statements = append(cc.a.Statements, sqlStep("INSERT INTO log VALUES (?)", int64Value(log)))
				got, res := heldBatch(t, cl, control, cc.a, func() {
					if got := cl.executeTx(t, cc.b); got.code != 0 {
						t.Fatalf("%s: batch B = %v, want its results", cc.name, got)
					}
				})
				t.Run(cc.name, func(t *testing.T) { cc.check(t, got, res) })
				// A and B commit, and write.
				want.commits += 2
				want.commitTimes += 2
				if cc.conflict {
					want.conflicts++
				}
				if got := batchTxCounts(t, s); got != want {
					t.Fatalf("%s: the metrics of BATCH_TX are %+v, want %+v", cc.name, got, want)
				}
			}
		},
	})
}
