package queryprocessor

import (
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/exec"
)

// A SELECT that sorts holds each row for which WHERE holds, and the account
// of the statement counts the key and the value of each of those rows as the
// table stores them. A SELECT in the order of the primary key holds no row.
// The account of the transaction counts the content of its record of the
// reads after each statement.
func TestTheAccountOfAStatementCountsTheRowsThatItHolds(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	fill(t, l, 50)
	tbl := tableOf(t, l, "t")
	tx := begin(t, l)
	// held is the size of the rows with an id up to 25, as the table
	// stores them.
	var held int64
	span := access.RowSpan(tbl.ID)
	err := tx.Scan(span.Start, span.End, func(key, value []byte) error {
		row, err := access.Table{Def: tbl}.DecodeRow(key, value)
		if err == nil && row[0].AsInt64() <= 25 {
			held += int64(len(key) + len(value))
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
		{"SELECT * FROM t WHERE id <= 25 ORDER BY s", held},
		{"SELECT * FROM t WHERE id <= 25 ORDER BY id", 0},
	} {
		parsed, err := parse(c.sql, 0, exec.EntryTransaction)
		if err != nil {
			t.Fatal(err)
		}
		st := tx.Statement(i)
		p, err := prepare(tx, parsed, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		if _, err := exec.Execute(tx, st, p, nil); err != nil {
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
