package bind

import (
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// bindCreateIndex binds CREATE INDEX [IF NOT EXISTS] <index> ON <table>
// (<column> [ASC | DESC], ...) [IN BACKGROUND]. It reads the names and the
// definition of the table through Reads, so the transaction reads the
// definition that it changes. With IF NOT EXISTS, a name that an index of
// the table has binds to Nothing, and the statement does not check its
// definition.
//
// It checks the definition of the index first: the name, and the columns,
// each of the table at most once, of a type that an index takes, with at
// most one Array. On a table that the transaction created, the statement
// builds the index at once, and IN BACKGROUND fails with INVALID_REQUEST.
// The table with the new index has at most maxEntrySets indexes and unique
// constraints.
// On another table, a job builds the index, and this server runs no job:
// the statement fails with UNIMPLEMENTED.
func (b *binder) bindCreateIndex(s *syntax.CreateIndex) (Statement, error) {
	t, schema, err := table(s.Table, b.catalog.Reads)
	if err != nil {
		return nil, err
	}
	short := s.Table.Name.Name
	full := schema + "." + short
	name := s.Name.Name
	if _, found := t.IndexByName(name); found {
		if s.IfNotExists {
			return &Nothing{}, nil
		}
		//msgcheck:allow the message and the metadata hold the names of an index and a table, which the rule allows
		return nil, dberr.New(reasons.ObjectAlreadyExists, fmt.Sprintf("the table %s already has an index with the name %s", full, name),
			dberr.Field(reasons.MetadataObjectType, "index"),
			//msgcheck:allow the name of an object is allowed in an error
			dberr.Field(reasons.MetadataObjectName, short+"."+name))
	}
	if err := types.CheckName("index", name); err != nil {
		return nil, err
	}
	columns, err := indexColumns(t, s.Columns, name, short, full)
	if err != nil {
		return nil, err
	}
	_, existed, err := b.catalog.Snapshot.Descriptor(t.ID)
	if err != nil {
		return nil, err
	}
	if existed {
		return nil, notBuilt("this server does not run CREATE INDEX on a table that the transaction did not create")
	}
	if s.InBackground {
		//msgcheck:allow the name of a table is allowed in an error
		return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the transaction created the table %s, so CREATE INDEX builds the index at once and takes no IN BACKGROUND; remove IN BACKGROUND", full))
	}
	def := t.Clone()
	id, err := def.AddIndex(name, columns)
	if err != nil {
		return nil, err
	}
	if err := checkEntrySets(def, full); err != nil {
		return nil, err
	}
	return &CreateIndex{Table: Table{Table: access.Table{Def: def, Name: full}, Schema: schema, Object: short}, Index: id}, nil
}

// indexColumns returns the columns cols of the key of the index name of the
// table t, whose name is short without its namespace and full with it. It
// fails with OBJECT_NOT_FOUND for a column that t does not have, and with
// INVALID_REQUEST for a column twice, for a column of a type that an index
// does not take, and for more than one Array column.
func indexColumns(t *catalog.Table, cols []*syntax.IndexColumn, name, short, full string) ([]catalog.IndexColumn, error) {
	out := make([]catalog.IndexColumn, len(cols))
	arrays := 0
	for i, c := range cols {
		pos, ok := t.ColumnIndexByName(c.Name.Name)
		if !ok {
			return nil, notFound("column", short+"."+c.Name.Name)
		}
		col := t.Columns[pos]
		indexable := col.Type.Kind().Ordered()
		if col.Type.Kind() == types.Array {
			arrays++
			indexable = col.Type.Elem().Kind().Ordered()
		}
		switch {
		case slices.ContainsFunc(out[:i], func(x catalog.IndexColumn) bool { return x.ID == col.ID }):
			//msgcheck:allow the names of an index, a table, and a column are allowed in an error
			return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the index %s of the table %s has the column %s twice", name, full, col.Name))
		case !indexable:
			//msgcheck:allow the message holds the names of an index, a table, a column, and a type, which the rule allows
			return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the index %s of the table %s has the column %s of the type %s; a column of an index does not have the type JSON, Struct, or Map, or an Array of them", name, full, col.Name, col.Type))
		}
		out[i] = catalog.IndexColumn{ID: col.ID, Descending: c.Desc}
	}
	if arrays > 1 {
		//msgcheck:allow the names of an index and a table are allowed in an error
		return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the index %s of the table %s has %d Array columns; an index has at most one", name, full, arrays))
	}
	return out, nil
}
