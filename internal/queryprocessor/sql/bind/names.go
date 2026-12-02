package bind

import (
	"fmt"
	"unicode/utf8"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// nameMaxBytes is the limit of the length of the name of an object, in
// bytes.
const nameMaxBytes = 63

// checkName returns INVALID_VALUE when name, the name that a statement gives
// to a new object of the type objectType, breaks the rule of the names of
// objects: at most nameMaxBytes bytes of lowercase letters, digits, and _,
// with a lowercase letter or _ first. The rule holds for a name in quotes
// too, and the server does not read an uppercase letter as its lowercase
// letter. The parser gives no empty name.
func checkName(objectType, name string) error {
	if len(name) > nameMaxBytes {
		start := name[:nameMaxBytes]
		for !utf8.ValidString(start) {
			start = start[:len(start)-1]
		}
		//msgcheck:allow the type of an object is a constant of the callers, and the message holds the start of the name of an object, which the rule allows
		return dberr.New(reasons.InvalidValue, fmt.Sprintf("the name of the %s that begins with %q has %d bytes, more than the limit of %d bytes of a name", objectType, start, len(name), nameMaxBytes))
	}
	for i := 0; i < len(name); i++ {
		switch c := name[i]; {
		case 'a' <= c && c <= 'z', c == '_', '0' <= c && c <= '9' && i > 0:
		case '0' <= c && c <= '9':
			//msgcheck:allow the type of an object is a constant of the callers, and the name of an object is allowed in an error
			return dberr.New(reasons.InvalidValue, fmt.Sprintf("the name of the %s %q begins with a digit; a name begins with a lowercase letter or _", objectType, name))
		case 'A' <= c && c <= 'Z':
			//msgcheck:allow the type of an object is a constant of the callers, and the name of an object is allowed in an error
			return dberr.New(reasons.InvalidValue, fmt.Sprintf("the name of the %s %q has an uppercase letter; write the name in lowercase", objectType, name))
		default:
			//msgcheck:allow the type of an object is a constant of the callers, and the name of an object is allowed in an error
			return dberr.New(reasons.InvalidValue, fmt.Sprintf("the name of the %s %q has a character that is not a lowercase letter, a digit, or _", objectType, name))
		}
	}
	return nil
}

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

// table returns the definition of the table name, and the name of its
// namespace. It reads the names and the definition from c. It returns
// OBJECT_NOT_FOUND when the namespace or the table does not exist.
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
	return t, nsName, nil
}
