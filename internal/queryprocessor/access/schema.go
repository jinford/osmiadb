package access

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
)

// CreateNamespace writes the definition of the new namespace n, and its name
// name.
func CreateNamespace(tx Txn, name string, n *catalog.Namespace) error {
	descriptor, err := catalog.EncodeDescriptor(n)
	if err != nil {
		return err
	}
	target, err := catalog.EncodeNameTarget(n.Object())
	if err != nil {
		return err
	}
	tx.Put(catalog.DescriptorKey(n.ID), descriptor)
	tx.Put(catalog.NameKey(catalog.NoNamespace, name), target)
	return nil
}

// DropNamespace removes the namespace id with the name name. It reads every
// name in the namespace, so a transaction that adds or removes an object in
// it conflicts with this one. When the namespace has an object, it fails
// with DEPENDENTS_EXIST, unless cascade is true: then it drops each object
// as DropTable does, after it reads the definition of the object. It holds
// the names of the objects in acct while it drops them.
func DropNamespace(tx Txn, acct *account.Statement, id catalog.ObjectID, name string, cascade bool) error {
	type object struct {
		name   string
		target catalog.NameTarget
	}
	var objects []object
	span := catalog.NameSpan(id)
	err := tx.Scan(span.Start, span.End, func(key, value []byte) error {
		_, n, err := catalog.DecodeNameKey(key)
		if err != nil {
			return err
		}
		target, err := catalog.DecodeNameTarget(value)
		if err != nil {
			return err
		}
		if !cascade {
			return dependentsExist(name, target, n)
		}
		if err := acct.Hold(len(key) + len(value)); err != nil {
			return err
		}
		objects = append(objects, object{name: n, target: target})
		return acct.Pass(len(key) + len(value))
	})
	if err != nil {
		return err
	}
	for _, o := range objects {
		if o.target.Kind != catalog.KindTable {
			return fmt.Errorf("drop the namespace %d: the name %q in it names a %s, and DROP SCHEMA drops only tables", id, o.name, o.target.Kind)
		}
		if _, found, err := catalog.Get(tx.Get).Descriptor(o.target.ID); err != nil {
			return err
		} else if !found {
			return fmt.Errorf("drop the namespace %d: the table %d has a name and no descriptor", id, o.target.ID)
		}
		DropTable(tx, id, o.name, o.target.ID)
		if err := acct.Pass(0); err != nil {
			return err
		}
	}
	tx.Delete(catalog.NameKey(catalog.NoNamespace, name))
	tx.Delete(catalog.DescriptorKey(id))
	return nil
}

// dependentsExist returns the DEPENDENTS_EXIST error of DROP SCHEMA of the
// namespace ns, which has the object target with the name name.
func dependentsExist(ns string, target catalog.NameTarget, name string) error {
	//msgcheck:allow the message holds the names and the kinds of objects, which the rule allows
	return dberr.New(reasons.DependentsExist, fmt.Sprintf("the namespace %s is not empty: it has the %s %s.%s; drop the objects in it first, or add CASCADE", ns, target.Kind, ns, name),
		dberr.Field(reasons.MetadataObjectType, "schema"),
		//msgcheck:allow the name of an object is allowed in an error
		dberr.Field(reasons.MetadataObjectName, ns))
}
