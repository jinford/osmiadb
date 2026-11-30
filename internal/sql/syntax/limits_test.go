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

// TestChainsDoNotNest checks that a long chain of AND, OR, or '||' adds no
// level of nesting, and that the parser walks it with a loop.
func TestChainsDoNotNest(t *testing.T) {
	for _, op := range []string{" AND ", " OR ", " || "} {
		const terms = 100_000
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

func Example_nesting() {
	_, err := Parse("SELECT " + strings.Repeat("(", MaxDepth+1) + "1" + strings.Repeat(")", MaxDepth+1))
	fmt.Println(err.Reason().Reason(), err)
	// Output: INVALID_VALUE the statement nests more than the limit of 1000 levels
}
