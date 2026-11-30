package main

import (
	"fmt"
	"io/fs"
	"strconv"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// retiredField is the field of the message of every list that holds the
// retired names: the names of the items that the list had before. No item
// can take a retired name, because an old program, an alert, or a dashboard
// would read the new item with the meaning of the old one.
const retiredField = "retired"

// retiredSpec is the field retiredField, for checkFields.
var retiredSpec = fieldSpec{"repeated string " + retiredField, retiredField, protoreflect.StringKind, true}

// checkRetired checks that no item of the list at p of root has a retired
// name. The name of an item is its first field. An item of a list with more
// than one field of items is checked in the same way.
func checkRetired(root fs.FS, p string, files *protoregistry.Files) error {
	data, md, err := readSource(root, p, files)
	if err != nil {
		return err
	}
	rf := md.Fields().ByName(retiredField)
	if rf == nil || rf.Kind() != protoreflect.StringKind || !rf.IsList() {
		return fmt.Errorf("%s: the message %s must have the field %q, which holds the names that no item can take again", p, md.FullName(), retiredSpec.decl)
	}
	msg, err := unmarshal(p, md, data)
	if err != nil {
		return err
	}
	retired := map[string]bool{}
	names := msg.Get(rf).List()
	for i := range names.Len() {
		name := names.Get(i).String()
		if retired[name] {
			return fmt.Errorf("%s: the retired name %q is not unique", p, name)
		}
		retired[name] = true
	}
	fields := md.Fields()
	for i := range fields.Len() {
		f := fields.Get(i)
		if !f.IsList() || f.Kind() != protoreflect.MessageKind {
			continue
		}
		items := msg.Get(f).List()
		for j := range items.Len() {
			item := items.Get(j).Message()
			name := itemName(item.Get(f.Message().Fields().Get(0)))
			if retired[name] {
				return fmt.Errorf("%s: item %d of %s: the name %q is retired; give the item another name, because an old program would read it with the meaning of the item that had the name before", p, j+1, f.Name(), name)
			}
		}
	}
	return nil
}

// itemName returns the text of the first field of an item: a string, or a
// number in decimal.
func itemName(v protoreflect.Value) string {
	switch x := v.Interface().(type) {
	case string:
		return x
	case uint32:
		return strconv.FormatUint(uint64(x), 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case int64:
		return strconv.FormatInt(x, 10)
	}
	return v.String()
}
