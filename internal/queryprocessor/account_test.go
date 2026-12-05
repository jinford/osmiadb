package queryprocessor

import (
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/statements"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/exec"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// A statement that holds a row for which WHERE holds counts the key and the
// value of the row as the table stores them: a SELECT that sorts and a
// DELETE count each row once. An UPDATE counts the row before and the row
// after; SET s = s keeps the size of the row, so it counts each row twice.
// Execute keeps the rows of the result of a SELECT, and counts their values
// with ValuesSize, not the rows that they come from. The account of the
// transaction counts the content of its record of the reads after each
// statement.
func TestTheAccountOfAStatementCountsTheRowsThatItHolds(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	fill(t, l, 50)
	tbl := tableOf(t, l, "t")
	tx := begin(t, l)
	// held is the size of the rows with an id up to 25, as the table
	// stores them. values is the size of their values in a result, and ids
	// of their ids alone.
	var held, values, ids int64
	span := access.RowSpan(tbl.ID)
	err := tx.Scan(nil, span.Start, span.End, func(key, value []byte) error {
		row, err := access.Table{Def: tbl}.DecodeRow(key, value)
		if err == nil && row[0].AsInt64() <= 25 {
			held += int64(len(key) + len(value))
			values += int64(access.ValuesSize(row))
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
		{"SELECT * FROM t WHERE id <= 25 ORDER BY s", held + values},
		{"SELECT * FROM t WHERE id <= 25 ORDER BY id", values},
		{"SELECT id FROM t WHERE id <= 25", ids},
		{"SELECT id FROM t WHERE id <= 25 ORDER BY s", held + ids},
		{"SELECT 1", int64(access.ValuesSize([]types.Value{types.Int64Value(1)}))},
		{"UPDATE t SET s = s WHERE id <= 25", 2 * held},
		{"DELETE FROM t WHERE id <= 25", held},
	} {
		parsed, err := parse(c.sql, 0, statements.RpcTransaction, tenant.ID{})
		if err != nil {
			t.Fatal(err)
		}
		st := tx.Statement(i)
		p, err := prepare(tx, parsed, nil, false)
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		if _, err := exec.Execute(tx, st, p, nil, nil); err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		if st.Memory() != c.want {
			t.Errorf("the account of %s counts %d bytes of rows, want %d", c.sql, st.Memory(), c.want)
		}
		if err := tx.Recount(); err != nil {
			t.Errorf("after %s: %v", c.sql, err)
		}
	}
}
