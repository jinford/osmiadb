package queryprocessor

import (
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/exec"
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
		parsed, err := parse(c.sql, 0, exec.EntryTransaction, tenant.ID{})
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
		parsed, err := parse(c.sql, 0, exec.EntryTransaction, tenant.ID{})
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
		parsed, err := parse(c.sql, 0, exec.EntryTransaction, tenant.ID{})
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
