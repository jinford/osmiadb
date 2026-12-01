package exec

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/sql/syntax"
)

// read reads the value at a key: Txn.Get for a read that decides the
// conflicts of the transaction, or Txn.Lookup for a definition that the
// statement only uses.
type read func(key []byte) (value []byte, found bool, err error)

// namespace returns the ID and the name of the namespace schema, or of the
// namespace public when schema is nil. It reads the name of the namespace
// with get. It returns OBJECT_NOT_FOUND when the namespace does not exist.
func namespace(schema *syntax.Ident, get read) (catalog.ObjectID, string, error) {
	if schema == nil {
		return catalog.PublicID, catalog.PublicName, nil
	}
	name := schema.Name
	value, found, err := get(catalog.NameKey(catalog.NoNamespace, name))
	if err != nil {
		return 0, "", err
	}
	if !found {
		return 0, "", notFound("schema", name)
	}
	target, err := catalog.DecodeNameTarget(value)
	if err != nil {
		return 0, "", err
	}
	if target.Kind != catalog.KindNamespace {
		return 0, "", fmt.Errorf("the name key of the namespace %q names a %s", name, target.Kind)
	}
	return target.ID, name, nil
}

// table returns the definition of the table name, and the name of the table
// with its namespace. It reads the names and the definition with get. It
// returns OBJECT_NOT_FOUND when the namespace or the table does not exist.
func table(name *syntax.ObjectName, get read) (*catalog.Table, string, error) {
	ns, nsName, err := namespace(name.Schema, get)
	if err != nil {
		return nil, "", err
	}
	full := nsName + "." + name.Name.Name
	value, found, err := get(catalog.NameKey(ns, name.Name.Name))
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, "", notFound("table", full)
	}
	target, err := catalog.DecodeNameTarget(value)
	if err != nil {
		return nil, "", err
	}
	if target.Kind != catalog.KindTable {
		return nil, "", notFound("table", full)
	}
	value, found, err = get(catalog.DescriptorKey(target.ID))
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, "", fmt.Errorf("the table %d has a name and no descriptor", target.ID)
	}
	d, err := catalog.DecodeDescriptor(target.ID, value)
	if err != nil {
		return nil, "", err
	}
	t, ok := d.(*catalog.Table)
	if !ok {
		return nil, "", fmt.Errorf("the name of the table %d names a descriptor of a %s", target.ID, d.Object().Kind)
	}
	return t, full, nil
}

// useTable returns the definition of the table name, which the statement
// only uses, and the name of the table with its namespace. It reads the
// names and the definition with Lookup, and records the use of the table in
// the transaction. A statement that names a table depends on it, also when
// it reads no key of the table.
func (r *run) useTable(name *syntax.ObjectName) (*catalog.Table, string, error) {
	t, full, err := table(name, r.tx.Lookup)
	if err != nil {
		return nil, "", err
	}
	r.tx.UseTable(t.ID)
	return t, full, nil
}

// notFound returns the OBJECT_NOT_FOUND error of the object of the type
// objectType with the name name.
func notFound(objectType, name string) error {
	//msgcheck:allow the message and the metadata hold the type and the name of an object, which the rule allows
	return dberr.New(reasons.ObjectNotFound, fmt.Sprintf("the %s %s does not exist", objectType, name),
		//msgcheck:allow the type of an object is a constant of the callers
		dberr.Field(reasons.MetadataObjectType, objectType),
		//msgcheck:allow the name of an object is allowed in an error
		dberr.Field(reasons.MetadataObjectName, name))
}
