package exec

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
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
	t, err := r.useTable(s.Table)
	if err != nil {
		return Result{}, err
	}
	sc := tableScope(t, s.Table, nil)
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
	var removed []access.Change
	err = r.scan(kr, where, func(old access.Row, _ int) (bool, error) {
		removed = append(removed, access.Change{Old: &old, N: len(removed)})
		return true, nil
	})
	if err != nil {
		return Result{}, err
	}
	if err := access.Apply(r.tx, r.acct, t, "the rows that the statement removes", removed...); err != nil {
		return Result{}, err
	}
	if len(removed) > 0 {
		access.Wrote(r.tx, t)
	}
	return Result{Count: uint64(len(removed)), HasCount: true}, nil
}
