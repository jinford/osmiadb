package exec

import (
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/sql/syntax"
	"github.com/osmiadb/osmia/internal/types"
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
	t, name, err := table(s.Table, r.tx.Lookup)
	if err != nil {
		return Result{}, err
	}
	targets, err := insertColumns(s.Columns, t.Columns, name)
	if err != nil {
		return Result{}, err
	}
	for i, values := range s.Values {
		if len(values) != len(targets) {
			return Result{}, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the row %d of VALUES has %d values, and the statement inserts %d columns", i+1, len(values), len(targets)))
		}
		row := make([]types.Value, len(t.Columns))
		for j, e := range values {
			if row[targets[j]], err = r.value(e, t.Columns[targets[j]].Type); err != nil {
				return Result{}, err
			}
		}
		for j, c := range t.Columns {
			if row[j].IsNull() && !c.Type.Nullable {
				//msgcheck:allow the message and the metadata hold the names of a table and a column, which the rule allows
				return Result{}, dberr.New(reasons.NotNullViolation, fmt.Sprintf("the column %s of the table %s does not allow NULL", c.Name, name),
					//msgcheck:allow the name of a table is allowed in an error
					dberr.Field(reasons.MetadataTable, name),
					//msgcheck:allow the name of a column is allowed in an error
					dberr.Field(reasons.MetadataColumn, c.Name))
			}
		}
		key, value, err := t.EncodeRow(row)
		if err != nil {
			return Result{}, err
		}
		_, found, err := r.tx.Get(key)
		if err != nil {
			return Result{}, err
		}
		if found {
			//msgcheck:allow the message and the metadata hold the names of a table and a constraint, which the rule allows
			return Result{}, dberr.New(reasons.UniqueViolation, fmt.Sprintf("the row %d of VALUES has the primary key of a row that the table %s has; the constraint %s keeps the primary key unique", i+1, name, t.PrimaryKey.Name),
				//msgcheck:allow the name of a table is allowed in an error
				dberr.Field(reasons.MetadataTable, name),
				//msgcheck:allow the name of a constraint is allowed in an error
				dberr.Field(reasons.MetadataConstraint, t.PrimaryKey.Name))
		}
		r.tx.Put(key, value)
	}
	return Result{Count: uint64(len(s.Values)), HasCount: true}, nil
}

// insertColumns returns the position in cols of each column that an INSERT
// writes: the columns that names gives, or every column when names is nil.
// table is the name of the table, with its namespace.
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
