package syntax

import (
	"fmt"
	"runtime/debug"
	"strings"
	"testing"
)

func TestStatementSize(t *testing.T) {
	// A string literal fills the statement up to the size.
	statement := func(size int) string {
		const head, tail = "SELECT '", "'"
		return head + strings.Repeat("x", size-len(head)-len(tail)) + tail
	}
	if _, err := Parse(statement(MaxStatementBytes)); err != nil {
		t.Errorf("a statement of %d bytes fails: %v", MaxStatementBytes, err)
	}
	checkError(t, statement(MaxStatementBytes+1), "INVALID_VALUE", -1, "the statement is 1048577 bytes, which exceeds the limit of 1048576 bytes")
}

// nestings build a statement of each kind of nesting, with n levels.
var nestings = map[string]func(n int) string{
	"parentheses": func(n int) string {
		return "SELECT " + strings.Repeat("(", n) + "1" + strings.Repeat(")", n)
	},
	"unary minus": func(n int) string { return "SELECT " + strings.Repeat("- ", n) + "1" },
	"NOT":         func(n int) string { return "SELECT " + strings.Repeat("NOT ", n) + "TRUE" },
	"function arguments": func(n int) string {
		return "SELECT " + strings.Repeat("f(", n) + "1" + strings.Repeat(")", n)
	},
	"scalar subqueries": func(n int) string {
		return "SELECT " + strings.Repeat("(SELECT ", n) + "1" + strings.Repeat(")", n)
	},
	"EXISTS": func(n int) string {
		return "SELECT " + strings.Repeat("EXISTS (SELECT ", n) + "1" + strings.Repeat(")", n)
	},
	"IN": func(n int) string {
		return "SELECT " + strings.Repeat("a IN (", n) + "1" + strings.Repeat(")", n)
	},
	"IN with subqueries": func(n int) string {
		return "SELECT " + strings.Repeat("a IN (SELECT ", n) + "1" + strings.Repeat(")", n)
	},
	"CASE": func(n int) string {
		return "SELECT " + strings.Repeat("CASE WHEN TRUE THEN ", n) + "1" + strings.Repeat(" END", n)
	},
	"CAST": func(n int) string {
		return "SELECT " + strings.Repeat("CAST(", n) + "1" + strings.Repeat(" AS INT64)", n)
	},
	"types": func(n int) string {
		return "SELECT CAST(1 AS " + strings.Repeat("Array(", n-1) + "INT64" + strings.Repeat(")", n-1) + ")"
	},
	"ARRAY": func(n int) string {
		return "SELECT " + strings.Repeat("ARRAY[", n) + "1" + strings.Repeat("]", n)
	},
	"STRUCT": func(n int) string {
		return "SELECT " + strings.Repeat("STRUCT(", n) + "1" + strings.Repeat(")", n)
	},
	"MAP": func(n int) string {
		return "SELECT " + strings.Repeat("MAP[1 => ", n) + "1" + strings.Repeat("]", n)
	},
	"indexes": func(n int) string {
		return "SELECT " + strings.Repeat("a[", n) + "1" + strings.Repeat("]", n)
	},
	"WITH": func(n int) string {
		return strings.Repeat("WITH a AS (", n) + "SELECT 1" + strings.Repeat(") SELECT 1", n)
	},
	"EXPLAIN": func(n int) string { return strings.Repeat("EXPLAIN ", n) + "SELECT 1" },
	"rows of VALUES": func(n int) string {
		return "INSERT INTO t VALUES (" + strings.Repeat("(", n-1) + "1" + strings.Repeat(")", n-1) + ")"
	},
	"CHECK": func(n int) string {
		return "CREATE TABLE t (a INT64, CHECK (" + strings.Repeat("(", n-1) + "a" + strings.Repeat(")", n-1) + "))"
	},
	"mixed": func(n int) string {
		var b, e strings.Builder
		b.WriteString("SELECT ")
		for i := range n {
			switch i % 4 {
			case 0:
				b.WriteString("(")
				e.WriteString(")")
			case 1:
				b.WriteString("- ")
			case 2:
				b.WriteString("f(")
				e.WriteString(")")
			case 3:
				b.WriteString("(SELECT ")
				e.WriteString(")")
			}
		}
		end := []rune(e.String())
		for i, j := 0, len(end)-1; i < j; i, j = i+1, j-1 {
			end[i], end[j] = end[j], end[i]
		}
		return b.String() + "1" + string(end)
	},
}

func TestNestingLimit(t *testing.T) {
	for name, build := range nestings {
		if _, err := Parse(build(MaxDepth)); err != nil {
			t.Errorf("%s: %d levels fail: %v", name, MaxDepth, err)
		}
		checkError(t, build(MaxDepth+1), "INVALID_VALUE", -1, "the statement nests more than the limit of 1000 levels")
	}
}

// from returns a FROM with n items.
func from(n int) string { return "FROM t" + strings.Repeat(" CROSS JOIN t", n-1) }

// joins build a statement with n levels of nesting, some of them the items
// of the FROM of a query.
var joins = map[string]func(n int) string{
	"the items of FROM": func(n int) string { return "SELECT 1 " + from(n) },
	"the items of SELECT": func(n int) string {
		return "SELECT 1, ((1)), 1 " + from(n-2)
	},
	"ON": func(n int) string { return "SELECT 1 " + from(n-3) + " JOIN t ON (TRUE) CROSS JOIN t" },
	"WHERE": func(n int) string {
		return "SELECT 1 " + from(n-3) + " WHERE (((TRUE)))"
	},
	"GROUP BY and HAVING": func(n int) string {
		return "SELECT 1 " + from(n-2) + " GROUP BY (a) HAVING ((TRUE))"
	},
	"ORDER BY": func(n int) string { return "SELECT 1 " + from(n-1) + " ORDER BY (a)" },
	"LIMIT and OFFSET": func(n int) string {
		return "SELECT 1 " + from(n-2) + " ORDER BY a LIMIT (1) OFFSET ((1))"
	},
	"a function in FROM": func(n int) string {
		return "SELECT 1 " + from(n-3) + " CROSS JOIN unnest((a)) AS u"
	},
	"a subquery in the items of SELECT": func(n int) string {
		return "SELECT (SELECT 1 " + from(n-3) + ") FROM t CROSS JOIN t"
	},
	"a subquery in ON": func(n int) string {
		return "SELECT 1 FROM t JOIN t ON EXISTS (SELECT 1 " + from(n-4) + ") CROSS JOIN t"
	},
	"a subquery in WHERE": func(n int) string {
		return "SELECT 1 FROM t WHERE a IN (SELECT 1 " + from(n-2) + ")"
	},
	"a subquery in ORDER BY": func(n int) string {
		return "SELECT 1 FROM t CROSS JOIN t ORDER BY (SELECT 1 " + from(n-3) + ")"
	},
	"a subquery in each query": func(n int) string {
		return "SELECT (SELECT (SELECT 1 " + from(n-6) + ") FROM t CROSS JOIN t) FROM t CROSS JOIN t"
	},
	// Two subqueries of one query are not inside each other.
	"two subqueries": func(n int) string {
		sub := "(SELECT 1 " + from(n-2) + ")"
		return "SELECT " + sub + " FROM t WHERE " + sub + " = " + sub
	},
	// The parts of a UNION are not inside each other: the query counts
	// the items of the part with the most.
	"UNION": func(n int) string {
		return "SELECT 1 " + from(n) + " UNION SELECT 1 " + from(n) + " UNION ALL SELECT 1"
	},
	"the nesting of another part of a UNION": func(n int) string {
		return "SELECT ((1)) FROM t UNION SELECT 1 " + from(n-2) + " ORDER BY 1"
	},
	"WITH": func(n int) string {
		return "WITH a AS (SELECT 1 " + from(n-3) + ") SELECT 1 FROM a CROSS JOIN a"
	},
	"INSERT ... SELECT": func(n int) string { return "INSERT INTO t SELECT 1 " + from(n) },
	"EXPLAIN":           func(n int) string { return "EXPLAIN SELECT 1 " + from(n-1) },
	// The table of a DELETE and of an UPDATE is no item of the FROM of a
	// query.
	"a subquery of DELETE": func(n int) string {
		return "DELETE FROM t WHERE EXISTS (SELECT 1 " + from(n-1) + ")"
	},
	"a subquery of UPDATE": func(n int) string {
		return "UPDATE t SET a = (SELECT 1 " + from(n-1) + ")"
	},
}

// An item of the FROM of a query is a level of nesting, around everything
// that the query holds: the levels of each of its clauses, and the queries
// inside it, with the items of their FROM.
func TestTheItemsOfFromAreLevelsOfNesting(t *testing.T) {
	for name, build := range joins {
		if _, err := Parse(build(MaxDepth)); err != nil {
			t.Errorf("%s: %d levels fail: %v", name, MaxDepth, err)
		}
		checkError(t, build(MaxDepth+1), "INVALID_VALUE", -1, "the statement nests more than the limit of 1000 levels")
		// The same statement with fewer items of FROM is far under the
		// limit, so the items are what the statement counts.
		if _, err := Parse(build(MaxDepth / 2)); err != nil {
			t.Errorf("%s: %d levels fail: %v", name, MaxDepth/2, err)
		}
	}
}

// TestChainsDoNotNest checks that a long chain of the operators of one level
// adds no level of nesting, and that the parser keeps it as one node.
func TestChainsDoNotNest(t *testing.T) {
	const terms = 100_000
	for _, op := range []string{" AND ", " OR ", " || "} {
		sql := "SELECT " + strings.Repeat("a"+op, terms-1) + "a"
		parsed, err := Parse(sql)
		if err != nil {
			t.Errorf("a chain of %d terms of %q fails: %v", terms, op, err)
			continue
		}
		chain := parsed.Statement.(*Query).Selects[0].Items[0].Expr.(*Chain)
		if len(chain.Terms) != terms {
			t.Errorf("the chain of %q has %d terms, want %d", op, len(chain.Terms), terms)
		}
	}
	for _, step := range []string{" + a", " - a", " * a", " / a", " % a", "[1]", "->'k'", "->>'k'"} {
		sql := "SELECT a" + strings.Repeat(step, terms)
		parsed, err := Parse(sql)
		if err != nil {
			t.Errorf("a chain of %d steps of %q fails: %v", terms, step, err)
			continue
		}
		fold, ok := parsed.Statement.(*Query).Selects[0].Items[0].Expr.(*Fold)
		if !ok || len(fold.Steps) != terms {
			t.Errorf("the chain of %q is not one node with %d steps", step, terms)
		}
	}
}

// maxStack is the stack that the parse of a statement at the limit of the
// nesting may use. Go stops the process when the stack of a goroutine
// exceeds the limit that debug.SetMaxStack sets, so a parse that needs more
// stack ends the test binary.
const maxStack = 4 << 20

// TestStackAtTheNestingLimit parses each kind of nesting at the limit with
// the stack limited to maxStack.
func TestStackAtTheNestingLimit(t *testing.T) {
	old := debug.SetMaxStack(maxStack)
	defer debug.SetMaxStack(old)
	for name, build := range nestings {
		if _, err := Parse(build(MaxDepth)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestStackOfAChainAtTheStatementLimit parses statements of the largest size
// that are one long chain of '+' or '->', with the stack limited to maxStack.
// Each chain is one node.
func TestStackOfAChainAtTheStatementLimit(t *testing.T) {
	old := debug.SetMaxStack(maxStack)
	defer debug.SetMaxStack(old)
	for _, step := range []string{" + a", "->'k'"} {
		const head = "SELECT a"
		n := (MaxStatementBytes - len(head)) / len(step)
		parsed, err := Parse(head + strings.Repeat(step, n))
		if err != nil {
			t.Errorf("a chain of %d steps of %q fails: %v", n, step, err)
			continue
		}
		fold, ok := parsed.Statement.(*Query).Selects[0].Items[0].Expr.(*Fold)
		if !ok || len(fold.Steps) != n {
			t.Errorf("the chain of %q is not one node with %d steps", step, n)
		}
	}
}

func Example_nesting() {
	_, err := Parse("SELECT " + strings.Repeat("(", MaxDepth+1) + "1" + strings.Repeat(")", MaxDepth+1))
	fmt.Println(err.Reason().Reason(), err)
	// Output: INVALID_VALUE the statement nests more than the limit of 1000 levels
}
