package exec

import (
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// runInsert runs INSERT INTO <table> [(<column>, ...)] VALUES (...), ....
// A column that the statement does not name gets NULL. Each row reads its
// primary key through Get, so the transaction reads that the key does not
// exist. The count is the number of the rows.
func runInsert(r *run, s *syntax.Insert) (Result, error) {
	switch {
	case s.Query != nil:
		return Result{}, notBuilt("this server does not run INSERT ... SELECT")
	case s.OnConflict != nil:
		return Result{}, notBuilt("this server does not run INSERT ... ON CONFLICT")
	case s.Returning != nil:
		return Result{}, notBuilt("this server does not run RETURNING")
	case s.InBackground:
		return Result{}, notBuilt("this server does not run IN BACKGROUND")
	}
	t, name, err := r.useTable(s.Table)
	if err != nil {
		return Result{}, err
	}
	targets, err := insertColumns(s.Columns, t.Columns, s.Table.Name.Name)
	if err != nil {
		return Result{}, err
	}
	// The statement checks every expression before it writes a row.
	rows := make([][]*expr, len(s.Values))
	for i, values := range s.Values {
		if len(values) != len(targets) {
			return Result{}, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the row %d of VALUES has %d values, and the statement inserts %d columns", i+1, len(values), len(targets)))
		}
		rows[i] = make([]*expr, len(values))
		for j, e := range values {
			if rows[i][j], err = r.assigned(e, t.Columns[targets[j]], &scope{}); err != nil {
				return Result{}, err
			}
		}
	}
	for i, values := range rows {
		row := make([]types.Value, len(t.Columns))
		for j, x := range values {
			if row[targets[j]], err = x.eval(nil); err != nil {
				return Result{}, err
			}
		}
		key, value, err := encodeRow(t, name, row)
		if err != nil {
			return Result{}, err
		}
		_, found, err := r.tx.Get(key)
		if err != nil {
			return Result{}, err
		}
		if found {
			return Result{}, duplicateKey(t, name, rowNumber(i, "VALUES"))
		}
		r.tx.Put(key, value)
		if err := r.acct.Pass(len(key) + len(value)); err != nil {
			return Result{}, err
		}
	}
	r.wroteRows(t, name)
	return Result{Count: uint64(len(s.Values)), HasCount: true}, nil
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
