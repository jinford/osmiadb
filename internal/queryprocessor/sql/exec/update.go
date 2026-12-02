package exec

import (
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// runUpdate runs UPDATE <table> SET <column> = <expression>, ... [WHERE
// <condition>]. It reads the range of the primary key that WHERE gives
// through Scan, and changes each row for which WHERE holds. The expressions
// of SET read the values of the row before the statement. A row whose
// primary key changes moves to its new key. The primary key stays unique
// over the statement as a whole: the statement first removes the rows that
// move, and then writes them, so that a row can take the key that another
// row of the statement leaves. The count is the number of the rows for
// which WHERE holds, also those whose values do not change.
func runUpdate(r *run, s *syntax.Update) (Result, error) {
	switch {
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
	targets := make([]int, len(s.Set))
	values := make([]*expr, len(s.Set))
	for i, a := range s.Set {
		pos, ok := t.Def.ColumnIndexByName(a.Column.Name)
		if !ok {
			return Result{}, notFound("column", s.Table.Name.Name+"."+a.Column.Name)
		}
		if slices.Contains(targets[:i], pos) {
			//msgcheck:allow the name of a column is allowed in an error
			return Result{}, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the statement sets the column %s twice", a.Column.Name))
		}
		targets[i] = pos
		if values[i], err = r.assigned(a.Value, t.Def.Columns[pos], sc); err != nil {
			return Result{}, err
		}
	}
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
	var changes []access.Change
	err = r.scan(kr, where, func(old access.Row, _ int) (bool, error) {
		row := slices.Clone(old.Values)
		for i, x := range values {
			v, err := x.eval(old.Values)
			if err != nil {
				return false, err
			}
			row[targets[i]] = v
		}
		next, err := access.Encode(t, row)
		if err != nil {
			return false, err
		}
		changes = append(changes, access.Change{Old: &old, New: &next, N: len(changes)})
		return true, nil
	})
	if err != nil {
		return Result{}, err
	}
	if err := access.Apply(r.tx, r.acct, t, "the rows that the statement changes", changes...); err != nil {
		return Result{}, err
	}
	if len(changes) > 0 {
		access.Wrote(r.tx, t)
	}
	return Result{Count: uint64(len(changes)), HasCount: true}, nil
}
