package queryprocessor

import (
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/gen/defs/statements"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/exec"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// A join reads the range of a joined table again for each row of the
// tables before it, and the record of the reads of its transaction keeps
// each range once: a table that the join reads whole, and a range that
// does not depend on the row before it, are one read each, and a range
// that the row before it narrows is a read for each such row. So the
// record of a join grows with the ranges that it reads, and not with its
// rows.
func TestAJoinRecordsEachRangeThatItReadsOnce(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	fill(t, l, 50)
	tx := begin(t, l)
	for i, c := range []struct {
		sql   string
		rows  int
		reads int
	}{
		{"SELECT a.id FROM t AS a CROSS JOIN t AS b WHERE a.id <= 3", 150, 2},
		{"SELECT a.id FROM t AS a JOIN t AS b ON b.id = 7", 50, 2},
		{"SELECT a.id FROM t AS a JOIN t AS b ON b.id = 7 CROSS JOIN t AS c WHERE a.id <= 2", 100, 3},
		{"SELECT a.id FROM t AS a JOIN t AS b ON b.id = a.id", 50, 51},
		{"SELECT a.id FROM t AS a JOIN t AS b ON b.id = a.id - a.id + 9 LEFT JOIN t AS c ON c.id > b.id + 100", 50, 3},
	} {
		parsed, err := parse(c.sql, 0, statements.RpcTransaction, tenant.ID{})
		if err != nil {
			t.Fatal(err)
		}
		before := len(tx.Reads())
		st := tx.Statement(i)
		p, err := prepare(tx, parsed, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		res, err := exec.Execute(tx, st, p, nil, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		if got := len(tx.Reads()) - before; len(res.Rows) != c.rows || got != c.reads {
			t.Errorf("%s returns %d rows and records %d reads, want %d rows and %d reads", c.sql, len(res.Rows), got, c.rows, c.reads)
		}
		if err := tx.Recount(); err != nil {
			t.Errorf("after %s: %v", c.sql, err)
		}
	}
}

// ordersAndLines creates the tables o, of the orders, and l, of their
// lines, with their rows. The orders 2 and 4 have x = 0, the order 2 has no
// line, and the order 4 has one.
func ordersAndLines(t *testing.T, l *Processor) {
	t.Helper()
	batch(t, l,
		step("CREATE TABLE o (id INT64, x INT64, PRIMARY KEY (id))"),
		step("CREATE TABLE l (oid INT64, n INT64, PRIMARY KEY (oid, n))"),
		step("CREATE TABLE log (id INT64, PRIMARY KEY (id))"),
		step("INSERT INTO o VALUES (1, 1), (2, 0), (3, 1), (4, 0)"),
		step("INSERT INTO l VALUES (1, 1), (1, 2), (3, 1), (4, 1)"),
	)
}

// A join evaluates the first terms of WHERE as soon as it has the rows that
// they read, and reads nothing of the later tables for a row that such a
// term removes: the record of the reads has no range of the lines of an
// order that WHERE removed. A term after a term that reads a later table
// is evaluated after that table, so that the terms keep their order, and
// the join then reads the lines of every order.
//
// A term that fails for an order fails the statement only when a line joins
// the order: the join reads the lines of that order, and a row of an order
// with no line fails nothing.
func TestAJoinReadsNoLaterTableForARowThatAFirstTermOfWhereRemoves(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	ordersAndLines(t, l)
	tx := begin(t, l)
	const lines = "SELECT l.n FROM o JOIN l ON l.oid = o.id"
	for i, c := range []struct {
		sql   string
		rows  int
		reads int
	}{
		// The table of the orders, and the lines of each order.
		{lines, 4, 5},
		{lines + " WHERE o.x <> 0", 3, 3},
		{lines + " WHERE o.x <> 0 AND l.n > 1", 1, 3},
		{lines + " WHERE o.id > 0 AND o.x <> 0 AND l.n > 1 AND o.id < 4", 1, 3},
		{lines + " WHERE l.n > 0 AND o.x <> 0", 3, 5},
		{lines + " WHERE o.x + l.n > 1 AND o.x <> 0", 3, 5},
		{lines + " WHERE o.x <> 0 OR l.n > 5", 3, 5},
		{"SELECT l.n FROM o LEFT JOIN l ON l.oid = o.id WHERE o.x = 0", 2, 3},
		// The orders 1 and 3 have the lines 1, 2, and 1, and the join
		// reads the order of the lines that are not 2: the order 1, twice.
		{lines + " JOIN o AS p ON p.id = l.n WHERE o.x <> 0 AND l.n <> 2 AND p.x = 1", 2, 4},
		// The term fails for the order 2, which has no line.
		{lines + " WHERE o.id < 4 AND 10 / o.x > 0", 3, 4},
	} {
		parsed, err := parse(c.sql, 0, statements.RpcTransaction, tenant.ID{})
		if err != nil {
			t.Fatal(err)
		}
		before := len(tx.Reads())
		st := tx.Statement(i)
		p, err := prepare(tx, parsed, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		res, err := exec.Execute(tx, st, p, nil, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		if got := len(tx.Reads()) - before; len(res.Rows) != c.rows || got != c.reads {
			t.Errorf("%s returns %d rows and records %d reads, want %d rows and %d reads", c.sql, len(res.Rows), got, c.rows, c.reads)
		}
	}
	// The term fails for the order 4, which has a line.
	_, err := l.ExecuteTx(t.Context(), tenant.ID{}, []Step{step(lines + " WHERE 10 / o.x > 0")}, nil, nil)
	wantReason(t, "a join whose WHERE fails for an order with a line", err, reasons.DivisionByZero)
}

// A transaction with a join conflicts with a later write into a range that
// the join read. The join reads no line of an order that a first term of
// WHERE removes, so a new line of that order is no conflict. It reads the
// lines of an order that it keeps, and of every order when the term is
// after a term that reads the lines.
func TestAJoinDoesNotConflictOnTheLaterTablesOfARowThatWhereRemoves(t *testing.T) {
	const lines = "SELECT l.n FROM o JOIN l ON l.oid = o.id"
	for _, c := range []struct {
		name     string
		a, b     string
		conflict bool
	}{
		{"a term of the orders, and a line of an order that it removes", lines + " WHERE o.x <> 0", "INSERT INTO l VALUES (4, 2)", false},
		{"a term of the orders, and a line of an order with no line that it removes", lines + " WHERE o.x <> 0", "INSERT INTO l VALUES (2, 1)", false},
		{"a term of the orders, and a line of an order that it keeps", lines + " WHERE o.x <> 0", "INSERT INTO l VALUES (3, 2)", true},
		{"a term of the orders after a term of the lines, and a line of an order that it removes", lines + " WHERE l.n > 0 AND o.x <> 0", "INSERT INTO l VALUES (4, 2)", true},
		{"no WHERE, and a line of an order", lines, "INSERT INTO l VALUES (4, 2)", true},
		{"a term of the orders, and an order", lines + " WHERE o.x <> 0", "INSERT INTO o VALUES (5, 0)", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newEnv(t, true).start(t, &fixedClock{t0})
			ordersAndLines(t, l)
			a := begin(t, l)
			// A writes a row, so that its commit checks its reads.
			runIn(t, a, step(c.a), step("INSERT INTO log VALUES (1)"))
			batch(t, l, step(c.b))
			err := l.commit(t.Context(), a, l.adj.Commit)
			switch {
			case c.conflict && !errors.Is(err, errConflict):
				t.Errorf("the commit of A = %v, want a conflict", err)
			case !c.conflict && err != nil:
				t.Errorf("the commit of A = %v, want nil", err)
			}
		})
	}
}

// joinStack is the stack that a join at the limit of the nesting may use.
// Go stops the process when the stack of a goroutine exceeds the limit
// that debug.SetMaxStack sets, so a join that needs more stack ends the
// test binary.
const joinStack = 8 << 20

// A join of as many tables as the nesting of a statement allows runs with
// the stack limited to joinStack: the run of a join uses stack for each
// item of its FROM, and the limit of the nesting bounds it.
func TestAJoinAtTheNestingLimitRunsInASmallStack(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	fill(t, l, 3)
	var sql strings.Builder
	sql.WriteString("SELECT a0.id FROM t AS a0")
	for i := 1; i < syntax.MaxDepth; i++ {
		fmt.Fprintf(&sql, " JOIN t AS a%d ON a%d.id = a%d.id", i, i, i-1)
	}
	old := debug.SetMaxStack(joinStack)
	defer debug.SetMaxStack(old)
	if res := batch(t, l, step(sql.String())); len(res[0].Rows) != 3 {
		t.Errorf("the join of %d tables returns %d rows, want 3", syntax.MaxDepth, len(res[0].Rows))
	}
	_, err := l.ExecuteTx(t.Context(), tenant.ID{}, []Step{step(sql.String() + " CROSS JOIN t AS over")}, nil, nil)
	wantReason(t, "a join of one table over the limit of the nesting", err, reasons.InvalidValue)
}

// A join that sorts holds each joined row, and counts the rows of the
// tables that the row joins, as the tables store them. A row of a LEFT JOIN
// that joins no row counts the row of its left side alone. A join that
// does not sort holds no row of its tables. The rows over the limit of the
// working memory fail the statement with SIZE_LIMIT_EXCEEDED.
func TestAJoinCountsTheRowsThatItHolds(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	fill(t, l, 50)
	tbl := tableOf(t, l, "t")
	tx := begin(t, l)
	// held is the size of the rows with an id up to 25, as the table
	// stores them, and ids the size of their ids in a result.
	var held, ids int64
	span := access.RowSpan(tbl.ID)
	err := tx.Scan(span.Start, span.End, func(key, value []byte) error {
		row, err := access.Table{Def: tbl}.DecodeRow(key, value)
		if err == nil && row[0].AsInt64() <= 25 {
			held += int64(len(key) + len(value))
			ids += int64(access.ValuesSize(row[:1]))
		}
		return err
	})
	if err != nil || held == 0 {
		t.Fatalf("the scan of t = %v with %d bytes of rows up to 25, want rows", err, held)
	}
	for i, c := range []struct {
		sql  string
		want int64
	}{
		{"SELECT a.id FROM t AS a JOIN t AS b ON b.id = a.id WHERE a.id <= 25", ids},
		{"SELECT a.id FROM t AS a JOIN t AS b ON b.id = a.id WHERE a.id <= 25 ORDER BY b.s", 2*held + ids},
		{"SELECT a.id FROM t AS a LEFT JOIN t AS b ON b.id = a.id + 100 WHERE a.id <= 25 ORDER BY a.s", held + ids},
		{"SELECT a.id FROM t AS a LEFT JOIN t AS b ON b.id = a.id LEFT JOIN t AS c ON FALSE WHERE a.id <= 25 ORDER BY a.s", 2*held + ids},
	} {
		parsed, err := parse(c.sql, 0, statements.RpcTransaction, tenant.ID{})
		if err != nil {
			t.Fatal(err)
		}
		st := tx.Statement(i)
		p, err := prepare(tx, parsed, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		if _, err := exec.Execute(tx, st, p, nil, nil); err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		if st.Memory() != c.want {
			t.Errorf("the account of %s counts %d bytes of rows, want %d", c.sql, st.Memory(), c.want)
		}
	}
	// Each row of wide has a value of 16 KiB, and each row of the join of
	// wide with itself, three times, counts three of them: the sort holds
	// the rows up to the limit, of the 8,000 rows of the join.
	batch(t, l, step("CREATE TABLE wide (id INT64, s STRING, PRIMARY KEY (id))"))
	var steps []Step
	for id := range 20 {
		steps = append(steps, step("INSERT INTO wide VALUES (?, ?)", i64(int64(id)), str(strings.Repeat("w", 16<<10))))
	}
	batch(t, l, steps...)
	if rows := int64(20 * 20 * 20); rows*3*(16<<10) <= account.MemoryMax {
		t.Fatalf("the rows of the join have %d bytes, under the limit of %d bytes", rows*3*(16<<10), int64(account.MemoryMax))
	}
	tx = begin(t, l)
	for i, c := range []struct {
		sql  string
		over bool
	}{
		{"SELECT a.id FROM wide AS a CROSS JOIN wide AS b CROSS JOIN wide AS c ORDER BY c.s", true},
		{"SELECT a.id FROM wide AS a CROSS JOIN wide AS b CROSS JOIN wide AS c WHERE c.id = 1 ORDER BY c.s", false},
	} {
		parsed, err := parse(c.sql, 0, statements.RpcTransaction, tenant.ID{})
		if err != nil {
			t.Fatal(err)
		}
		st := tx.Statement(i)
		p, err := prepare(tx, parsed, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = exec.Execute(tx, st, p, nil, nil)
		if c.over {
			wantLimit(t, c.sql, err, reasons.SizeLimitExceeded, "statement_memory")
		} else if err != nil {
			t.Errorf("%s: %v, want the rows under the limit", c.sql, err)
		}
		if st.Memory() > account.MemoryMax {
			t.Errorf("the account of %s counts %d bytes, over the limit", c.sql, st.Memory())
		}
	}
}
