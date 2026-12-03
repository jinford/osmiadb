package exec

import (
	"errors"
	"testing"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// A statement keeps what a subquery builds for it: the first call of Keep
// for a subquery builds the result, and each later call returns it, also
// from a run of another subquery of the statement. The rows that the result
// holds count in the working memory of the statement until it ends, after
// the run in which it was built. A build that fails keeps nothing, and the
// statement then holds none of its rows: the next call builds again.
func TestAStatementKeepsWhatASubqueryBuildsForIt(t *testing.T) {
	node := fixed(1)
	node.trace = true
	r := newRunOf(t, node)
	r.kept = map[int]any{}
	q := &bind.Subquery{Index: 1}
	builds := 0
	build := func(hold func(int) error) (any, error) {
		builds++
		return builds, hold(100)
	}
	// The run of the subquery 0 builds the result of the subquery 1, through
	// the QueryRunner of its own Env.
	var inside any
	err := r.Run(&bind.Subquery{Index: 0}, nil, &bind.Env{Work: r.acct, Queries: r}, func(_ []types.Value, _ int) (bool, error) {
		var err error
		inside, err = node.envs[0].Queries.Keep(q, build)
		return true, err
	})
	if err != nil || inside != 1 {
		t.Fatalf("Keep in the run of a subquery = %v, %v, want the first build", inside, err)
	}
	for range 2 {
		if v, err := r.Keep(q, build); err != nil || v != 1 || builds != 1 || r.acct.Memory() != 100 {
			t.Errorf("Keep after the run = %v, %v after %d builds, and the statement holds %d bytes; want the first build, and 100", v, err, builds, r.acct.Memory())
		}
	}

	failed := errors.New("the build failed")
	other := &bind.Subquery{Index: 2}
	calls := 0
	_, err = r.Keep(other, func(hold func(int) error) (any, error) {
		calls++
		if err := hold(50); err != nil {
			return nil, err
		}
		return nil, failed
	})
	if !errors.Is(err, failed) || r.acct.Memory() != 100 {
		t.Errorf("Keep with a build that fails = %v, and the statement holds %d bytes; want the error, and 100", err, r.acct.Memory())
	}
	_, err = r.Keep(other, func(hold func(int) error) (any, error) {
		calls++
		return nil, hold(account.MemoryMax)
	})
	if e, ok := errors.AsType[*dberr.Error](err); !ok || e.Reason() != reasons.SizeLimitExceeded || calls != 2 || r.acct.Memory() != 100 {
		t.Errorf("Keep over the limit after a failed build = %v after %d builds, and the statement holds %d bytes; want SIZE_LIMIT_EXCEEDED after 2, and 100", err, calls, r.acct.Memory())
	}
}

// The executor passes each row of a subquery with its size.
func TestARunOfASubqueryPassesTheSizeOfEachRow(t *testing.T) {
	r := newRunOf(t, fixed(4, 5))
	var sizes []int
	err := r.Run(&bind.Subquery{Index: 0}, nil, &bind.Env{Work: r.acct, Queries: r}, func(_ []types.Value, size int) (bool, error) {
		sizes = append(sizes, size)
		return true, nil
	})
	if err != nil || len(sizes) != 2 || sizes[0] != 10 || sizes[1] != 10 {
		t.Errorf("the run of the subquery = %v with the sizes %v, want 10 for each row", err, sizes)
	}
}
