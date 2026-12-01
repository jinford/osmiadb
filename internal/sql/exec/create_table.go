package exec

import (
	"fmt"
	"slices"
	"strings"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/sql/syntax"
	"github.com/osmiadb/osmia/internal/types"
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

// runCreateTable runs CREATE TABLE [IF NOT EXISTS] <table> (<column> <type>,
// ..., [CONSTRAINT <name>] PRIMARY KEY (<column>, ...)). It reads the names
// of the namespace and of the table through Get, so the transaction reads
// that the name is not used. The table gets the object ID after the highest
// one that the instance gave. It reads that ID through Get too, so two
// transactions that create tables at the same time conflict, and do not
// give one ID twice. With IF NOT EXISTS, a name that a table already has
// leaves the catalog as it is, and the statement does not check its
// definition. DDL has no count.
func runCreateTable(r *run, s *syntax.CreateTable) (Result, error) {
	if s.TenantBy != nil {
		return Result{}, notBuilt("this server does not run TENANT BY")
	}
	ns, nsName, err := namespace(s.Name.Schema, r.tx.Get)
	if err != nil {
		return Result{}, err
	}
	name := s.Name.Name.Name
	full := nsName + "." + name
	nameKey := catalog.NameKey(ns, name)
	_, found, err := r.tx.Get(nameKey)
	if err != nil {
		return Result{}, err
	}
	if found {
		if s.IfNotExists {
			return Result{}, nil
		}
		//msgcheck:allow the message and the metadata hold the type and the name of an object, which the rule allows
		return Result{}, dberr.New(reasons.ObjectAlreadyExists, fmt.Sprintf("the namespace %s already has an object with the name of the table %s", nsName, full),
			dberr.Field(reasons.MetadataObjectType, "table"),
			//msgcheck:allow the name of an object is allowed in an error
			dberr.Field(reasons.MetadataObjectName, full))
	}
	value, found, err := r.tx.Get(catalog.IDCounterKey())
	if err != nil {
		return Result{}, err
	}
	if !found {
		return Result{}, fmt.Errorf("the catalog has no id_counter key")
	}
	highest, err := catalog.DecodeIDCounter(value)
	if err != nil {
		return Result{}, err
	}
	t, err := tableDefinition(highest+1, s, full)
	if err != nil {
		return Result{}, err
	}
	descriptor, err := catalog.EncodeDescriptor(t)
	if err != nil {
		return Result{}, err
	}
	target, err := catalog.EncodeNameTarget(t.Object())
	if err != nil {
		return Result{}, err
	}
	counter, err := catalog.EncodeIDCounter(t.ID)
	if err != nil {
		return Result{}, err
	}
	r.tx.Put(catalog.DescriptorKey(t.ID), descriptor)
	r.tx.Put(nameKey, target)
	r.tx.Put(catalog.IDCounterKey(), counter)
	return Result{}, nil
}

// tableDefinition returns the definition of the table with the object ID id
// that the statement s creates. full is the name of the table, with its
// namespace.
//
// The names of the table, of its columns, and of its primary key follow the
// rule of the names of objects. Two columns with one name give
// OBJECT_ALREADY_EXISTS, as the name of an object that exists does.
func tableDefinition(id catalog.ObjectID, s *syntax.CreateTable, full string) (*catalog.Table, error) {
	short := s.Name.Name.Name
	if err := checkName("table", short); err != nil {
		return nil, err
	}
	t := catalog.NewTable(id)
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
	return t, nil
}

// columnType returns the type of a column that the statement writes as typ.
func columnType(typ *syntax.Type) (types.Type, error) {
	nullable := typ.Kind == syntax.TypeNullable
	if nullable {
		typ = typ.Elem
	}
	kind, ok := columnKinds[typ.Kind]
	if !ok {
		if typ.Kind == syntax.TypeNullable {
			return types.Type{}, dberr.New(reasons.InvalidRequest, "a Nullable type holds a type that is not Nullable")
		}
		return types.Type{}, notBuilt("this server builds only the types INT64, STRING, BOOL, and Nullable of them")
	}
	return types.Type{Kind: kind, Nullable: nullable}, nil
}
