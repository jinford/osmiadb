package queryprocessor

import (
	"runtime/debug"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// chainStack is the stack that a statement of one long chain may use. Go
// stops the process when the stack of a goroutine exceeds the limit that
// debug.SetMaxStack sets, so a pass that recurses once per operand of the
// chain ends the test binary.
const chainStack = 4 << 20

// TestAStatementOfOneLongChainRunsInASmallStack runs with ExecuteTx
// statements of the largest size whose item is one chain of '+' or '->',
// with the stack limited to chainStack. Both run.
func TestAStatementOfOneLongChainRunsInASmallStack(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	batch(t, l, step(createT), step("CREATE TABLE j (id INT64, doc JSON, PRIMARY KEY (id))"))
	batch(t, l, step("INSERT INTO t (id, name, ok) VALUES (3, 'a', NULL)"),
		step(`INSERT INTO j (id, doc) VALUES (1, '{"k":{"k":1}}')`))

	old := debug.SetMaxStack(chainStack)
	defer debug.SetMaxStack(old)
	chain := func(head, s, tail string) (string, int) {
		n := (syntax.MaxStatementBytes - len(head) - len(tail)) / len(s)
		return head + strings.Repeat(s, n) + tail, n
	}

	sum, n := chain("SELECT id", " + id", " FROM t")
	res := batch(t, l, step(sum))
	if want := types.Int64Value(3 * int64(n+1)); len(res[0].Rows) != 1 || !types.Equal(res[0].Rows[0][0], want) {
		t.Errorf("the sum of %d terms = %v, want one row of %v", n+1, res[0].Rows, want)
	}

	// The third step finds no key k in 1, and the rest find none in NULL.
	path, n := chain("SELECT doc", "->'k'", " FROM j")
	res = batch(t, l, step(path))
	if len(res[0].Rows) != 1 || !res[0].Rows[0][0].IsNull() {
		t.Errorf("the chain of %d ->'k' = %v, want one row of NULL", n, res[0].Rows)
	}
}
