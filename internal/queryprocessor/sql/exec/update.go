package exec

import (
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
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
	t, name, err := r.useTable(s.Table)
	if err != nil {
		return Result{}, err
	}
	sc := tableScope(t, name, s.Table, nil)
	targets := make([]int, len(s.Set))
	values := make([]*expr, len(s.Set))
	for i, a := range s.Set {
		pos, ok := t.ColumnIndexByName(a.Column.Name)
		if !ok {
			return Result{}, notFound("column", s.Table.Name.Name+"."+a.Column.Name)
		}
		if slices.Contains(targets[:i], pos) {
			//msgcheck:allow the name of a column is allowed in an error
			return Result{}, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the statement sets the column %s twice", a.Column.Name))
		}
		targets[i] = pos
		if values[i], err = r.assigned(a.Value, t.Columns[pos], sc); err != nil {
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
	type change struct {
		oldKey, key, value []byte
	}
	var changes []change
	err = r.scan(kr, where, func(key, _ []byte, row []types.Value) (bool, error) {
		next := slices.Clone(row)
		for i, x := range values {
			v, err := x.eval(row)
			if err != nil {
				return false, err
			}
			next[targets[i]] = v
		}
		newKey, value, err := encodeRow(t, name, next)
		if err != nil {
			return false, err
		}
		changes = append(changes, change{oldKey: slices.Clone(key), key: newKey, value: value})
		return true, nil
	})
	if err != nil {
		return Result{}, err
	}
	for _, c := range changes {
		if string(c.oldKey) != string(c.key) {
			r.tx.Delete(c.oldKey)
		}
		if err := r.acct.Pass(len(c.oldKey)); err != nil {
			return Result{}, err
		}
	}
	for i, c := range changes {
		if string(c.oldKey) != string(c.key) {
			_, found, err := r.tx.Get(c.key)
			if err != nil {
				return Result{}, err
			}
			if found {
				return Result{}, duplicateKey(t, name, rowNumber(i, "the rows that the statement changes"))
			}
		}
		r.tx.Put(c.key, c.value)
		if err := r.acct.Pass(len(c.key) + len(c.value)); err != nil {
			return Result{}, err
		}
	}
	if len(changes) > 0 {
		r.wroteRows(t, name)
	}
	return Result{Count: uint64(len(changes)), HasCount: true}, nil
}
