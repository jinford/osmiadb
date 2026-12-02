package exec

import (
	"slices"

	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// runDelete runs DELETE FROM <table> [WHERE <condition>]. It reads the range
// of the primary key that WHERE gives through Scan, and removes each row for
// which WHERE holds. The count is the number of the rows that it removes.
func runDelete(r *run, s *syntax.Delete) (Result, error) {
	switch {
	case s.DeadLetters != nil:
		return Result{}, notBuilt("this server does not run DELETE FROM dead_letters(...)")
	case s.Returning != nil:
		return Result{}, notBuilt("this server does not run RETURNING")
	case s.InBackground:
		return Result{}, notBuilt("this server does not run IN BACKGROUND")
	}
	t, name, err := r.useTable(s.Table)
	if err != nil {
		return Result{}, err
	}
	sc := tableScope(t, name, s.Table, nil)
	var where *expr
	if s.Where != nil {
		if where, err = r.condition(s.Where, sc); err != nil {
			return Result{}, err
		}
	}
	kr, err := r.chooseRange(s.Where, sc)
	if err != nil {
		return Result{}, err
	}
	var removed [][]byte
	err = r.scan(kr, where, func(key, _ []byte, _ []types.Value) (bool, error) {
		removed = append(removed, slices.Clone(key))
		return true, nil
	})
	if err != nil {
		return Result{}, err
	}
	for _, key := range removed {
		r.tx.Delete(key)
		if err := r.acct.Pass(len(key)); err != nil {
			return Result{}, err
		}
	}
	if len(removed) > 0 {
		r.wroteRows(t, name)
	}
	return Result{Count: uint64(len(removed)), HasCount: true}, nil
}
