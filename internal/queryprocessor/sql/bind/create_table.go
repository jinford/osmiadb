package bind

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// defaultPrimaryKeyName is the name of a primary key that the statement does
// not name with CONSTRAINT.
const defaultPrimaryKeyName = "_pkey"

// reservedPrefix begins the names of the constraints that the DB gives. A
// name that the statement gives does not begin with it.
const reservedPrefix = "_"

// columnKinds holds the kind of each type that a column can have.
var columnKinds = map[syntax.TypeKind]types.Kind{
	syntax.TypeInt64:  types.Int64,
	syntax.TypeString: types.String,
	syntax.TypeBool:   types.Bool,
}

// bindCreateTable binds CREATE TABLE [IF NOT EXISTS] <table> (<column>
// <type>, ..., [CONSTRAINT <name>] PRIMARY KEY (<column>, ...)) [TENANT BY
// <column>]. It reads the names of the namespace and of the table through
// Reads, so the transaction reads that the name is not used. With IF NOT
// EXISTS, a name that an object already has binds to Nothing, and the
// statement does not check its definition.
func (b *binder) bindCreateTable(s *syntax.CreateTable) (Statement, error) {
	ns, nsName, err := namespace(s.Name.Schema, b.catalog.Reads)
	if err != nil {
		return nil, err
	}
	name := s.Name.Name.Name
	full := nsName + "." + name
	_, found, err := b.catalog.Reads.Name(ns, name)
	if err != nil {
		return nil, err
	}
	if found {
		if s.IfNotExists {
			return &Nothing{}, nil
		}
		//msgcheck:allow the message and the metadata hold the type and the name of an object, which the rule allows
		return nil, dberr.New(reasons.ObjectAlreadyExists, fmt.Sprintf("the namespace %s already has an object with the name of the table %s", nsName, full),
			dberr.Field(reasons.MetadataObjectType, "table"),
			//msgcheck:allow the name of an object is allowed in an error
			dberr.Field(reasons.MetadataObjectName, full))
	}
	t, err := tableDefinition(s, full)
	if err != nil {
		return nil, err
	}
	return &CreateTable{Namespace: ns, Name: name, Def: t}, nil
}

// bindDropTable binds DROP TABLE [IF EXISTS] <table> [CASCADE]. It reads the
// names of the namespace and of the table, and the definition of the table,
// through Reads, so the transaction reads the definition that it changes. No
// object depends on a table, so CASCADE binds to the same. With IF EXISTS, a
// table that does not exist binds to Nothing.
func (b *binder) bindDropTable(s *syntax.DropTable) (Statement, error) {
	t, _, err := table(s.Name, b.catalog.Reads)
	if err != nil {
		if e, ok := errors.AsType[*dberr.Error](err); ok && s.IfExists && e.Reason() == reasons.ObjectNotFound {
			return &Nothing{}, nil
		}
		return nil, err
	}
	ns, _, err := namespace(s.Name.Schema, b.catalog.Uses)
	if err != nil {
		return nil, err
	}
	return &DropTable{Namespace: ns, Name: s.Name.Name.Name, ID: t.ID}, nil
}

// tableDefinition returns the definition of the table that the statement s
// creates, with the object ID 0. full is the name of the table, with its
// namespace.
//
// The names of the table, of its columns, and of its primary key follow the
// rule of the names of objects. Two columns with one name give
// OBJECT_ALREADY_EXISTS, as the name of an object that exists does.
func tableDefinition(s *syntax.CreateTable, full string) (*catalog.Table, error) {
	short := s.Name.Name.Name
	if err := checkName("table", short); err != nil {
		return nil, err
	}
	t := catalog.NewTable(0)
	for _, c := range s.Columns {
		if err := checkName("column", c.Name.Name); err != nil {
			return nil, err
		}
		if c.Default != nil || c.AutoIncrement || c.Generated != nil {
			return nil, notBuilt("this server does not run DEFAULT, AUTO_INCREMENT, or AS (...) STORED")
		}
		typ, err := columnType(c.Type)
		if err != nil {
			return nil, err
		}
		if _, dup := t.ColumnIndexByName(c.Name.Name); dup {
			column := short + "." + c.Name.Name
			//msgcheck:allow the message and the metadata hold the names of a column and a table, which the rule allows
			return nil, dberr.New(reasons.ObjectAlreadyExists, fmt.Sprintf("the table %s has two columns with the name %s", full, c.Name.Name),
				dberr.Field(reasons.MetadataObjectType, "column"),
				//msgcheck:allow the name of an object is allowed in an error
				dberr.Field(reasons.MetadataObjectName, column))
		}
		if _, err := t.AddColumn(c.Name.Name, typ); err != nil {
			return nil, err
		}
	}
	var pk *syntax.Constraint
	for _, c := range s.Constraints {
		if c.Kind != syntax.ConstraintPrimaryKey {
			return nil, notBuilt("this server does not run UNIQUE and CHECK constraints")
		}
		if pk != nil {
			//msgcheck:allow the name of a table is allowed in an error
			return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the table %s has two primary keys; a table has one", full))
		}
		pk = c
	}
	if pk == nil {
		//msgcheck:allow the name of a table is allowed in an error
		return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the table %s has no primary key; a table has one", full))
	}
	pkName := defaultPrimaryKeyName
	if pk.Name != nil {
		pkName = pk.Name.Name
		if err := checkName("constraint", pkName); err != nil {
			return nil, err
		}
		if strings.HasPrefix(pkName, reservedPrefix) {
			//msgcheck:allow the name of a constraint is allowed in an error
			return nil, dberr.New(reasons.InvalidValue, fmt.Sprintf("the name of the constraint %s begins with %q, which the DB keeps for the names that it gives", pkName, reservedPrefix))
		}
	}
	ids := make([]catalog.ColumnID, len(pk.Columns))
	for i, c := range pk.Columns {
		pos, ok := t.ColumnIndexByName(c.Name)
		if !ok {
			return nil, notFound("column", short+"."+c.Name)
		}
		col := t.Columns[pos]
		switch {
		case col.Type.Nullable:
			//msgcheck:allow the names of a column and a table are allowed in an error
			return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the primary key of the table %s has the column %s, which allows NULL; a column of a primary key does not allow NULL", full, col.Name))
		case slices.Contains(ids[:i], col.ID):
			//msgcheck:allow the names of a column and a table are allowed in an error
			return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the primary key of the table %s has the column %s twice", full, col.Name))
		}
		ids[i] = col.ID
	}
	if err := t.SetPrimaryKey(pkName, ids); err != nil {
		return nil, err
	}
	if s.TenantBy != nil {
		if err := setTenantColumn(t, s.TenantBy.Name, short, full); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// setTenantColumn makes the column name the tenant column of t: the column
// of TENANT BY. The column is STRING or INT64, and does not allow NULL. The
// column can also be a column of the primary key. short and full are the
// name of the table without and with its namespace.
func setTenantColumn(t *catalog.Table, name, short, full string) error {
	pos, ok := t.ColumnIndexByName(name)
	if !ok {
		return notFound("column", short+"."+name)
	}
	col := t.Columns[pos]
	switch {
	case !tenant.ColumnKind(col.Type.Kind):
		//msgcheck:allow the message holds the names of a column, a table, and a type, which the rule allows
		return dberr.New(reasons.InvalidRequest, fmt.Sprintf("the column %s of TENANT BY of the table %s has the type %s; the column of TENANT BY has the type STRING or INT64", col.Name, full, col.Type))
	case col.Type.Nullable:
		//msgcheck:allow the names of a column and a table are allowed in an error
		return dberr.New(reasons.InvalidRequest, fmt.Sprintf("the column %s of TENANT BY of the table %s allows NULL; the column of TENANT BY does not allow NULL", col.Name, full))
	}
	t.TenantColumn = col.ID
	return nil
}

// columnType returns the type of a column that the statement writes as typ.
func columnType(typ *syntax.Type) (types.Type, error) {
	nullable := typ.Kind == syntax.TypeNullable
	if nullable {
		typ = typ.Elem
	}
	kind, ok := columnKinds[typ.Kind]
	if !ok {
		return types.Type{}, notBuilt("this server builds only the types INT64, STRING, BOOL, and Nullable of them")
	}
	return types.Type{Kind: kind, Nullable: nullable}, nil
}
