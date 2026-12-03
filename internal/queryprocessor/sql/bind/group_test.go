package bind

import (
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// columnsText returns the names and the types of cols, as name:type, joined
// by spaces.
func columnsText(cols []Column) string {
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = c.Name + ":" + c.Type.String()
	}
	return strings.Join(parts, " ")
}

// A query is grouped when it has GROUP BY or HAVING, or an item of its
// SELECT calls an aggregate function outside a subquery. Its keys are the
// expressions of GROUP BY, and its aggregates the calls in the items, in
// HAVING, and in ORDER BY. A column of a key is read by its name with or
// without the name of its table, and an expression of a key is read as the
// statement writes it, with a name in quotes or not, and a function name in
// any case. The result of count is INT64, and the results of the other
// aggregate functions are Nullable.
func TestAGroupedQueryReadsItsKeysAndItsAggregates(t *testing.T) {
	c := twoTables(t)
	for _, tt := range []struct {
		sql              string
		keys, aggregates int
		having           bool
		columns          string
	}{
		{"SELECT name FROM t", 0, 0, false, "name:STRING"},
		{"SELECT (SELECT count(*) FROM u) AS n FROM t", 0, 0, false, "n:Nullable(INT64)"},
		{"SELECT name, count(*) AS n FROM t GROUP BY name", 1, 1, false, "name:STRING n:INT64"},
		{"SELECT t.name, id + 1 AS i FROM t GROUP BY name, t.id", 2, 0, false, "name:STRING i:INT64"},
		{`SELECT lower("name") AS l FROM t GROUP BY LOWER(name)`, 1, 0, false, "l:STRING"},
		{"SELECT count(*) AS n, sum(id) AS s, avg(id) AS a, min(name) AS m, count(DISTINCT name) AS d FROM t", 0, 5, false, "n:INT64 s:Nullable(INT64) a:Nullable(DECIMAL(38, 9)) m:Nullable(STRING) d:INT64"},
		{"SELECT 1 AS one FROM t HAVING TRUE", 0, 0, true, "one:INT64"},
		{"SELECT name FROM t GROUP BY name HAVING max(id) > 1 ORDER BY count(*)", 1, 2, true, "name:STRING"},
		{"SELECT tag, count(*) AS n FROM u, unnest(u.tags) AS tag GROUP BY tag", 1, 1, false, "tag:STRING n:INT64"},
	} {
		s := selectIn(t, tt.sql, c)
		q := &s.Query
		if len(q.Keys) != tt.keys || len(q.Aggregates) != tt.aggregates || (q.Having != nil) != tt.having || columnsText(q.Columns) != tt.columns {
			t.Errorf("%s has %d keys, %d aggregates, HAVING %t, and the columns %s; want %d, %d, %t, and %s",
				tt.sql, len(q.Keys), len(q.Aggregates), q.Having != nil, columnsText(q.Columns), tt.keys, tt.aggregates, tt.having, tt.columns)
		}
	}
}

// A grouped query that reads a column of FROM outside its keys and the
// arguments of its aggregates fails with INVALID_REQUEST, and so does an
// expression that is not a key as written. An aggregate function outside the
// items, HAVING, and ORDER BY of a grouped query fails with INVALID_REQUEST,
// and so does one whose argument reads the columns of an enclosing query
// alone. GROUP BY with the position of an item fails with UNIMPLEMENTED.
func TestAGroupedQueryFailsForAColumnOutsideItsKeys(t *testing.T) {
	c := twoTables(t)
	for _, tt := range []struct {
		sql  string
		want reasons.Error
	}{
		{"SELECT name, id FROM t GROUP BY name", reasons.InvalidRequest},
		{"SELECT id, count(*) AS n FROM t", reasons.InvalidRequest},
		{"SELECT * FROM t GROUP BY id", reasons.InvalidRequest},
		{"SELECT t.* FROM t GROUP BY id, name", reasons.Error{}},
		{"SELECT lower(t.name) AS l FROM t GROUP BY lower(name)", reasons.InvalidRequest},
		{"SELECT lower(name || '') AS l FROM t GROUP BY lower(name)", reasons.InvalidRequest},
		{"SELECT id + 2 AS i FROM t GROUP BY id + 1", reasons.InvalidRequest},
		{"SELECT name FROM t GROUP BY name HAVING id > 1", reasons.InvalidRequest},
		{"SELECT name FROM t GROUP BY name ORDER BY id", reasons.InvalidRequest},
		{"SELECT name, (SELECT u.ref FROM u WHERE u.id = t.id) AS r FROM t GROUP BY name", reasons.InvalidRequest},
		{"SELECT id FROM t WHERE count(*) > 1", reasons.InvalidRequest},
		{"SELECT u.id FROM u, unnest(ARRAY[count(*)]) AS n", reasons.InvalidRequest},
		{"SELECT count(*) AS n FROM t GROUP BY count(*)", reasons.InvalidRequest},
		{"SELECT max(count(*)) AS n FROM t", reasons.InvalidRequest},
		{"SELECT id FROM t ORDER BY count(*)", reasons.InvalidRequest},
		{"SELECT DISTINCT count(*) AS n FROM t ORDER BY count(*)", reasons.InvalidRequest},
		{"SELECT id FROM t LIMIT count(*)", reasons.InvalidRequest},
		{"UPDATE t SET name = max(name)", reasons.InvalidRequest},
		{"SELECT (SELECT count(t.id) FROM u) AS n FROM t", reasons.InvalidRequest},
		{"SELECT (SELECT count(t.id + u.id) FROM u) AS n FROM t", reasons.Error{}},
		{"SELECT name FROM t GROUP BY 1", reasons.Unimplemented},
	} {
		_, err := bindIn(t, tt.sql, c, c)
		if got := reasonOf(err); got != tt.want {
			t.Errorf("bind of %s = %v, want the reason %v", tt.sql, err, tt.want)
		}
	}
}
