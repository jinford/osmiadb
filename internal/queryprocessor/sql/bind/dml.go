package bind

import (
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// bindInsert binds INSERT INTO <table> [(<column>, ...)] VALUES (...), ....
// A column that the statement does not name gets NULL. It checks every
// expression, so the statement fails before it writes a row when one does
// not bind.
func (b *binder) bindInsert(s *syntax.Insert) (Statement, error) {
	switch {
	case s.Query != nil:
		return nil, notBuilt("this server does not run INSERT ... SELECT")
	case s.OnConflict != nil:
		return nil, notBuilt("this server does not run INSERT ... ON CONFLICT")
	case s.Returning != nil:
		return nil, notBuilt("this server does not run RETURNING")
	case s.InBackground:
		return nil, notBuilt("this server does not run IN BACKGROUND")
	}
	t, err := b.useTable(s.Table)
	if err != nil {
		return nil, err
	}
	targets, err := insertColumns(s.Columns, t.Def.Columns, t.Object)
	if err != nil {
		return nil, err
	}
	rows := make([][]*Expr, len(s.Values))
	for i, values := range s.Values {
		if len(values) != len(targets) {
			return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the row %d of VALUES has %d values, and the statement inserts %d columns", i+1, len(values), len(targets)))
		}
		rows[i] = make([]*Expr, len(values))
		for j, e := range values {
			if rows[i][j], err = b.assigned(e, t.Def.Columns[targets[j]], &scope{}); err != nil {
				return nil, err
			}
		}
	}
	return &Insert{Table: t, Targets: targets, Rows: rows}, nil
}

// insertColumns returns the position in cols of each column that an INSERT
// writes: the columns that names gives, or every column when names is nil.
// table is the name of the table, without its namespace.
func insertColumns(names []*syntax.Ident, cols []catalog.Column, table string) ([]int, error) {
	if names == nil {
		all := make([]int, len(cols))
		for i := range all {
			all[i] = i
		}
		return all, nil
	}
	targets := make([]int, len(names))
	for i, n := range names {
		pos := slices.IndexFunc(cols, func(c catalog.Column) bool { return c.Name == n.Name })
		if pos < 0 {
			return nil, notFound("column", table+"."+n.Name)
		}
		if slices.Contains(targets[:i], pos) {
			//msgcheck:allow the name of a column is allowed in an error
			return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the statement names the column %s twice", n.Name))
		}
		targets[i] = pos
	}
	return targets, nil
}

// bindUpdate binds UPDATE <table> SET <column> = <expression>, ... [WHERE
// <condition>]. The expressions of SET read the values of the row before the
// statement.
func (b *binder) bindUpdate(s *syntax.Update) (Statement, error) {
	switch {
	case s.Returning != nil:
		return nil, notBuilt("this server does not run RETURNING")
	case s.InBackground:
		return nil, notBuilt("this server does not run IN BACKGROUND")
	}
	t, err := b.useTable(s.Table)
	if err != nil {
		return nil, err
	}
	sc := tableScope(t, nil)
	out := &Update{Table: t, Targets: make([]int, len(s.Set)), Values: make([]*Expr, len(s.Set))}
	for i, a := range s.Set {
		pos, ok := t.Def.ColumnIndexByName(a.Column.Name)
		if !ok {
			return nil, notFound("column", t.Object+"."+a.Column.Name)
		}
		if slices.Contains(out.Targets[:i], pos) {
			//msgcheck:allow the name of a column is allowed in an error
			return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the statement sets the column %s twice", a.Column.Name))
		}
		out.Targets[i] = pos
		if out.Values[i], err = b.assigned(a.Value, t.Def.Columns[pos], sc); err != nil {
			return nil, err
		}
	}
	if s.Where != nil {
		if out.Where, err = b.condition(s.Where, sc); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// bindDelete binds DELETE FROM <table> [WHERE <condition>].
func (b *binder) bindDelete(s *syntax.Delete) (Statement, error) {
	switch {
	case s.DeadLetters != nil:
		return nil, notBuilt("this server does not run DELETE FROM dead_letters(...)")
	case s.Returning != nil:
		return nil, notBuilt("this server does not run RETURNING")
	case s.InBackground:
		return nil, notBuilt("this server does not run IN BACKGROUND")
	}
	t, err := b.useTable(s.Table)
	if err != nil {
		return nil, err
	}
	out := &Delete{Table: t}
	if s.Where != nil {
		if out.Where, err = b.condition(s.Where, tableScope(t, nil)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// bindTruncateTable binds TRUNCATE TABLE <table>. The statement only uses
// the definition of the table, as DELETE does.
func (b *binder) bindTruncateTable(s *syntax.TruncateTable) (Statement, error) {
	if s.Tenant != nil {
		return nil, notBuilt("this server does not run TRUNCATE TABLE ... FOR TENANT")
	}
	t, err := b.useTable(s.Table)
	if err != nil {
		return nil, err
	}
	return &TruncateTable{Table: t}, nil
}
