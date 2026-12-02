package exec

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// reads returns the catalog that tx reads with Get: each name and each
// definition that a statement reads with it decides the conflicts of the
// transaction, and is decoded at each read. DDL reads so the objects that it
// changes, and the names that it checks.
func reads(tx Txn) catalog.Reader { return catalog.Get(tx.Get) }

// namespace returns the ID and the name of the namespace schema, or of the
// namespace public when schema is nil. It reads the name of the namespace
// from c. It returns OBJECT_NOT_FOUND when the namespace does not exist.
func namespace(schema *syntax.Ident, c catalog.Reader) (catalog.ObjectID, string, error) {
	if schema == nil {
		return catalog.PublicID, catalog.PublicName, nil
	}
	name := schema.Name
	target, found, err := c.Name(catalog.NoNamespace, name)
	if err != nil {
		return 0, "", err
	}
	if !found {
		return 0, "", notFound("schema", name)
	}
	if target.Kind != catalog.KindNamespace {
		return 0, "", fmt.Errorf("the name key of the namespace %q names a %s", name, target.Kind)
	}
	return target.ID, name, nil
}

// table returns the definition of the table name, and the name of the table
// with its namespace. It reads the names and the definition from c. It
// returns OBJECT_NOT_FOUND when the namespace or the table does not exist.
func table(name *syntax.ObjectName, c catalog.Reader) (*catalog.Table, string, error) {
	ns, nsName, err := namespace(name.Schema, c)
	if err != nil {
		return nil, "", err
	}
	full := nsName + "." + name.Name.Name
	target, found, err := c.Name(ns, name.Name.Name)
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, "", notFound("table", full)
	}
	if target.Kind != catalog.KindTable {
		return nil, "", notFound("table", full)
	}
	d, found, err := c.Descriptor(target.ID)
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, "", fmt.Errorf("the table %d has a name and no descriptor", target.ID)
	}
	t, ok := d.(*catalog.Table)
	if !ok {
		return nil, "", fmt.Errorf("the name of the table %d names a descriptor of a %s", target.ID, d.Object().Kind)
	}
	return t, full, nil
}

// useTable returns the definition of the table name, which the statement
// only uses, and the name of the table with its namespace. It reads the
// names and the definition from the catalog of the transaction, and records
// the use of the table in the transaction. A statement that names a table
// depends on it, also when it reads no key of the table. The definition is
// shared, so the statement does not change it.
func (r *run) useTable(name *syntax.ObjectName) (*catalog.Table, string, error) {
	t, full, err := table(name, r.tx.Catalog())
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
