package queryprocessor

import (
	"runtime/debug"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// chainStack is the stack that a statement of one long chain may use. Go
// stops the process when the stack of a goroutine exceeds the limit that
// debug.SetMaxStack sets, so a pass that recurses once per operand of the
// chain ends the test binary.
const chainStack = 4 << 20

// TestAStatementOfOneLongChainRunsInASmallStack runs with ExecuteTx
// statements of the largest size whose item is one chain of '+' or '->',
// with the stack limited to chainStack. The sum runs, and the chain of '->'
// gets UNIMPLEMENTED.
func TestAStatementOfOneLongChainRunsInASmallStack(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	batch(t, l, step(createT), step("INSERT INTO t VALUES (3, 'a', NULL)"))

	old := debug.SetMaxStack(chainStack)
	defer debug.SetMaxStack(old)
	const head, tail = "SELECT id", " FROM t"
	chain := func(s string) (string, int) {
		n := (syntax.MaxStatementBytes - len(head) - len(tail)) / len(s)
		return head + strings.Repeat(s, n) + tail, n
	}

	sum, n := chain(" + id")
	res := batch(t, l, step(sum))
	if want := types.Int64Value(3 * int64(n+1)); len(res[0].Rows) != 1 || !types.Equal(res[0].Rows[0][0], want) {
		t.Errorf("the sum of %d terms = %v, want one row of %v", n+1, res[0].Rows, want)
	}

	path, _ := chain("->'k'")
	_, err := l.ExecuteTx(t.Context(), tenant.ID{}, []Step{step(path)}, nil, nil)
	wantReason(t, "ExecuteTx of a chain of ->", err, reasons.Unimplemented)
}
