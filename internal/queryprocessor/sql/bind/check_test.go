package bind

import (
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"

	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
)

// The table keeps the text of the condition of each CHECK constraint, which
// bound when CREATE TABLE made the constraint. A text that no longer parses
// or binds is a defect of the DB: an INSERT and an UPDATE of the table fail
// with an error that is no error of a request, and a SELECT binds.
func TestAStoredCheckThatDoesNotBindIsADefect(t *testing.T) {
	for _, cond := range []string{"id >", "nope > 0", "id + 1"} {
		tbl := items(t).Clone()
		if _, err := tbl.AddCheck("_check", catalog.Expression{SQL: cond}); err != nil {
			t.Fatal(err)
		}
		var reads int
		c := oneTable{t: tbl, reads: &reads}
		for _, sql := range []string{"INSERT INTO t (id) VALUES (1, 'a')", "UPDATE t SET name = 'b'"} {
			_, err := bindIn(t, sql, c, c)
			if err == nil || reasonOf(err) != (reasons.Error{}) {
				t.Errorf("bind %q with the condition %q = %v, want an error that is no error of a request", sql, cond, err)
			}
		}
		if _, err := bindIn(t, "SELECT * FROM t", c, c); err != nil {
			t.Errorf("bind of a SELECT with the condition %q: %v", cond, err)
		}
	}
}
