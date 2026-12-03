package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// defsDir holds the data of the lists, one .txtpb file for each list.
const defsDir = "defs"

// listGoDir holds the Go package of each list.
const listGoDir = "internal/gen/defs"

// source is a list that defgen has read and checked.
type source interface {
	// rows returns the lines of a table range of the list. table names one
	// table of the list, or is "" for the main table. body holds the lines
	// that the range has now.
	rows(table string, body []string) ([]string, error)
	// goFiles returns the Go code of the list.
	goFiles() (outputs, error)
}

// listReader reads a list whose items need more than one cell of a table for
// each field, or whose Go code is more than the items. The list is the file
// at p of root, which is the root of the repository.
type listReader func(root fs.FS, p string, files *protoregistry.Files) (source, error)

// listReaders maps the name of a list to its reader. readList reads every
// other list.
var listReaders = map[string]listReader{
	"cli":       readCLI,
	"events":    readEvents,
	"functions": readFunctions,
	"keys":      readKeys,
	"metrics":   readMetrics,
	"operators": readOperators,
	"reasons": func(root fs.FS, p string, files *protoregistry.Files) (source, error) {
		return readReasons(root, p, files)
	},
	"reservedwords":   readReservedWords,
	"serverexitcodes": readExitCodes,
	"serverflags":     readServerFlags,
	"statements":      readStatements,
	"storagefixed":    readStorageFixed,
	"systemviews":     readSystemViews,
	"sqltypes": func(root fs.FS, p string, files *protoregistry.Files) (source, error) {
		return readSQLTypes(root, p, files)
	},
}

// list is a list with one table, in which each field of an item fills one
// cell. defgen has read and checked it.
type list struct {
	path   string    // the slash-separated path of the .txtpb file from the root
	fields []field   // the fields of an item, in the order of the schema; the first is "name"
	items  [][]value // the values of the fields of each item, in the order of the file
}

// fieldKind is the kind of a field of an item.
type fieldKind int

const (
	stringField  fieldKind = iota // a string
	stringsField                  // a repeated string
	enumField                     // an enum
)

// field is one field of an item.
type field struct {
	name string
	kind fieldKind
	enum protoreflect.EnumDescriptor // the enum of an enumField
}

// value is the value of one field of an item. Only the member for the kind
// of the field is set.
type value struct {
	str  string
	strs []string
	enum protoreflect.EnumValueDescriptor
}

// texts returns the strings of a string or a repeated string field.
func (v value) texts() []string {
	if v.enum != nil {
		return nil
	}
	if v.strs != nil {
		return v.strs
	}
	return []string{v.str}
}

var (
	// listNameRE matches the name of a list. The name is also the name of a
	// Go package.
	listNameRE = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	// itemNameRE matches the name of an item. Each part between the
	// separators becomes one word of a Go identifier.
	itemNameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*([._-][A-Za-z0-9]+)*$`)
)

// readLists reads and checks every list in defsDir of root. When root has a
// list, it calls schemas for the compiled Protobuf files of the buf
// workspace.
func readLists(root fs.FS, schemas func() (*protoregistry.Files, error)) (map[string]source, error) {
	paths, err := fs.Glob(root, path.Join(defsDir, "*.txtpb"))
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	files, err := schemas()
	if err != nil {
		return nil, err
	}
	lists := map[string]source{}
	for _, p := range paths {
		read, ok := listReaders[strings.TrimSuffix(path.Base(p), ".txtpb")]
		if !ok {
			read = func(root fs.FS, p string, files *protoregistry.Files) (source, error) {
				return readList(root, p, files)
			}
		}
		l, err := read(root, p, files)
		if err != nil {
			return nil, err
		}
		if err := checkRetired(root, p, files); err != nil {
			return nil, err
		}
		lists[p] = l
	}
	return lists, nil
}

// buildSchemas compiles every Protobuf file of the buf workspace.
func buildSchemas(tmp string) (*protoregistry.Files, error) {
	out := filepath.Join(tmp, "schemas.binpb")
	if err := goTool("buf", "build", "--as-file-descriptor-set", "--output", out); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(data, &set); err != nil {
		return nil, fmt.Errorf("read the output of buf build: %w", err)
	}
	return protodesc.NewFiles(&set)
}

// readList reads the list in the .txtpb file at p of root. The header
// comments of the file name the schema.
func readList(root fs.FS, p string, files *protoregistry.Files) (*list, error) {
	data, md, err := readSource(root, p, files)
	if err != nil {
		return nil, err
	}
	itemsField, err := checkShape(md)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	msg, err := unmarshal(p, md, data)
	if err != nil {
		return nil, err
	}

	itemFields := itemsField.Message().Fields()
	l := &list{path: p}
	for i := range itemFields.Len() {
		l.fields = append(l.fields, newField(itemFields.Get(i)))
	}
	values := msg.Get(itemsField).List()
	for i := range values.Len() {
		item := values.Get(i).Message()
		row := make([]value, itemFields.Len())
		for j, f := range l.fields {
			v, err := f.read(item.Get(itemFields.Get(j)))
			if err != nil {
				return nil, fmt.Errorf("%s: item %d: the field %s %w", p, i+1, f.name, err)
			}
			row[j] = v
		}
		l.items = append(l.items, row)
	}
	if err := l.checkNames(); err != nil {
		return nil, err
	}
	if err := l.checkRules(); err != nil {
		return nil, err
	}
	return l, nil
}

// readSource reads the .txtpb file at p of root, and returns its content and
// the message that its header comments name.
func readSource(root fs.FS, p string, files *protoregistry.Files) ([]byte, protoreflect.MessageDescriptor, error) {
	if name := strings.TrimSuffix(path.Base(p), ".txtpb"); !listNameRE.MatchString(name) {
		return nil, nil, fmt.Errorf("%s: the name of a list must be lowercase letters and digits, because it is the name of a Go package", p)
	}
	data, err := fs.ReadFile(root, p)
	if err != nil {
		return nil, nil, err
	}
	md, err := schema(p, data, files)
	if err != nil {
		return nil, nil, err
	}
	return data, md, nil
}

// unmarshal reads data as a message of md.
func unmarshal(p string, md protoreflect.MessageDescriptor, data []byte) (protoreflect.Message, error) {
	msg := dynamicpb.NewMessage(md)
	if err := (prototext.UnmarshalOptions{}).Unmarshal(data, msg); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return msg, nil
}

// name returns the name of the list, which is also the name of its Go
// package.
func (l *list) name() string {
	return strings.TrimSuffix(path.Base(l.path), ".txtpb")
}

// schema returns the message that the header comments of a .txtpb file name.
func schema(p string, data []byte, files *protoregistry.Files) (protoreflect.MessageDescriptor, error) {
	var file, message string
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "#") {
			break
		}
		if v, ok := strings.CutPrefix(line, "# proto-file:"); ok {
			file = strings.TrimSpace(v)
		}
		if v, ok := strings.CutPrefix(line, "# proto-message:"); ok {
			message = strings.TrimSpace(v)
		}
	}
	if file == "" || message == "" {
		return nil, fmt.Errorf("%s: the file must begin with the comments \"# proto-file: <file>\" and \"# proto-message: <message>\"", p)
	}
	d, err := files.FindDescriptorByName(protoreflect.FullName(message))
	md, ok := d.(protoreflect.MessageDescriptor)
	if err != nil || !ok || md.ParentFile().Path() != file {
		return nil, fmt.Errorf("%s: the schema file %s has no message %s", p, file, message)
	}
	return md, nil
}

// newField returns the field of an item for fd. checkShape has checked fd.
func newField(fd protoreflect.FieldDescriptor) field {
	f := field{name: string(fd.Name())}
	switch {
	case fd.Kind() == protoreflect.EnumKind:
		f.kind, f.enum = enumField, fd.Enum()
	case fd.IsList():
		f.kind = stringsField
	}
	return f
}

// read returns the value of the field f in v. An enum must have a value of
// the enum other than the zero value, because the zero value means that the
// field is not set.
func (f field) read(v protoreflect.Value) (value, error) {
	switch f.kind {
	case enumField:
		n := v.Enum()
		ev := f.enum.Values().ByNumber(n)
		switch {
		case n == 0:
			return value{}, fmt.Errorf("is not set, or has the zero value of the enum %s; set one of the other values", f.enum.FullName())
		case ev == nil:
			return value{}, fmt.Errorf("has the number %d, which is not a value of the enum %s", n, f.enum.FullName())
		}
		return value{enum: ev}, nil
	case stringsField:
		vs := v.List()
		out := make([]string, vs.Len())
		for i := range vs.Len() {
			out[i] = vs.Get(i).String()
		}
		return checkLineBreaks(value{strs: out})
	case stringField:
	}
	return checkLineBreaks(value{str: v.String()})
}

// checkLineBreaks returns v, or an error when a string of v has a line
// break.
func checkLineBreaks(v value) (value, error) {
	for _, s := range v.texts() {
		if err := oneLine(s); err != nil {
			return value{}, err
		}
	}
	return v, nil
}

// oneLine fails when a text has a line break, because each text fills one
// cell of a table.
func oneLine(s string) error {
	if strings.ContainsAny(s, "\r\n") {
		return errors.New("has a line break, but an item must fit in one row of a table")
	}
	return nil
}

// enumPrefix returns the prefix of the names of the values of an enum: its
// name in upper snake case, and "_". buf lint requires this prefix.
func enumPrefix(e protoreflect.EnumDescriptor) string {
	var b strings.Builder
	name := string(e.Name())
	for i, r := range name {
		if i > 0 && unicode.IsUpper(r) && !unicode.IsUpper(rune(name[i-1])) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToUpper(r))
	}
	return b.String() + "_"
}

// shortName returns the name of an enum value without the prefix, in
// lowercase. A cell of the table shows this name.
func shortName(ev protoreflect.EnumValueDescriptor) string {
	return strings.ToLower(strings.TrimPrefix(string(ev.Name()), enumPrefix(ev.Parent().(protoreflect.EnumDescriptor))))
}

// checkShape checks that md has the shape of a list, and returns the field
// that holds the items. A list has two fields: a repeated message, and then
// the retired names. The first
// field of an item is "string name". Every field of an item is a string, a
// repeated string, or an enum, because each field fills one cell of a table.
// The name of each value of an enum begins with the prefix of the enum.
func checkShape(md protoreflect.MessageDescriptor) (protoreflect.FieldDescriptor, error) {
	fields := md.Fields()
	if fields.Len() != 2 || !fields.Get(0).IsList() || fields.Get(0).Kind() != protoreflect.MessageKind {
		return nil, fmt.Errorf("the message %s must have exactly two fields: a repeated message that holds the items, and then %q", md.FullName(), retiredSpec.decl)
	}
	if f := fields.Get(1); string(f.Name()) != retiredField || f.Kind() != protoreflect.StringKind || !f.IsList() {
		return nil, fmt.Errorf("the message %s must have exactly two fields: a repeated message that holds the items, and then %q", md.FullName(), retiredSpec.decl)
	}
	item := fields.Get(0).Message()
	itemFields := item.Fields()
	if itemFields.Len() == 0 || itemFields.Get(0).Name() != "name" {
		return nil, fmt.Errorf("the first field of the message %s must be \"string name\"", item.FullName())
	}
	for i := range itemFields.Len() {
		f := itemFields.Get(i)
		switch {
		case f.Kind() == protoreflect.StringKind:
		case f.Kind() == protoreflect.EnumKind && !f.IsList():
			e := f.Enum()
			for j := range e.Values().Len() {
				if v := e.Values().Get(j); !strings.HasPrefix(string(v.Name()), enumPrefix(e)) {
					return nil, fmt.Errorf("the value %s of the enum %s must begin with %q, because a cell of the table shows the value without it", v.Name(), e.FullName(), enumPrefix(e))
				}
			}
		default:
			return nil, fmt.Errorf("the field %s must be a string, a repeated string, or an enum, because it fills one cell of a table", f.FullName())
		}
	}
	if f := itemFields.Get(0); f.IsList() || f.Kind() != protoreflect.StringKind {
		return nil, fmt.Errorf("the first field of the message %s must be \"string name\"", item.FullName())
	}
	return fields.Get(0), nil
}

// checkNames checks that the names of the items are valid and unique, and
// that the items and the enums give distinct Go identifiers.
func (l *list) checkNames() error {
	idents := map[string]string{"Item": "the type Item", "All": "the function All"}
	for _, e := range l.enums() {
		ids := map[string]string{enumType(e): "the enum " + string(e.FullName())}
		for _, ev := range enumValues(e) {
			ids[enumConst(ev)] = fmt.Sprintf("the value %s of the enum %s", ev.Name(), e.FullName())
		}
		for _, id := range slices.Sorted(maps.Keys(ids)) {
			if other, ok := idents[id]; ok {
				return fmt.Errorf("%s: %s gives the Go identifier %s, which %s also gives", l.path, ids[id], id, other)
			}
			idents[id] = ids[id]
		}
	}
	names := make([]string, len(l.items))
	for i, item := range l.items {
		names[i] = item[0].str
	}
	return checkItemNames(l.path, names, idents)
}

// checkItemNames checks that the names of the items of the list at p are
// valid and unique, and that they give distinct Go identifiers. idents maps
// each other identifier of the Go package of the list to what gives it.
func checkItemNames(p string, names []string, idents map[string]string) error {
	idents = maps.Clone(idents)
	seen := map[string]bool{}
	for i, name := range names {
		if !itemNameRE.MatchString(name) {
			return fmt.Errorf("%s: item %d: the name %q must be letters and digits, with one \"_\", \"-\", or \".\" between them", p, i+1, name)
		}
		if seen[name] {
			return fmt.Errorf("%s: item %d: the name %q is not unique", p, i+1, name)
		}
		seen[name] = true
		id := goName(name)
		if other, ok := idents[id]; ok {
			return fmt.Errorf("%s: item %d: the name %q gives the Go identifier %s, which %s also gives", p, i+1, name, id, other)
		}
		idents[id] = strconv.Quote(name)
	}
	return nil
}

// enums returns the enums of the fields of an item, in the order of the
// fields, each one once.
func (l *list) enums() []protoreflect.EnumDescriptor {
	var out []protoreflect.EnumDescriptor
	for _, f := range l.fields {
		if f.kind == enumField && !slices.Contains(out, f.enum) {
			out = append(out, f.enum)
		}
	}
	return out
}

// enumValues returns the values of an enum other than the zero value. The
// zero value is not the value of any item.
func enumValues(e protoreflect.EnumDescriptor) []protoreflect.EnumValueDescriptor {
	var out []protoreflect.EnumValueDescriptor
	for i := range e.Values().Len() {
		if ev := e.Values().Get(i); ev.Number() != 0 {
			out = append(out, ev)
		}
	}
	return out
}

// enumType returns the name of the Go type for an enum.
func enumType(e protoreflect.EnumDescriptor) string {
	name := string(e.Name())
	return strings.ToUpper(name[:1]) + name[1:]
}

// enumConst returns the name of the Go constant for an enum value.
func enumConst(ev protoreflect.EnumValueDescriptor) string {
	return enumType(ev.Parent().(protoreflect.EnumDescriptor)) + goName(shortName(ev))
}

// goName returns the exported Go identifier for a name. Each part between
// the separators "_", "-", and "." becomes one word.
func goName(name string) string {
	var b strings.Builder
	for part := range strings.FieldsFuncSeq(name, func(r rune) bool { return r == '_' || r == '-' || r == '.' }) {
		lower := strings.ToLower(part)
		b.WriteString(strings.ToUpper(lower[:1]) + lower[1:])
	}
	return b.String()
}

// goFiles returns the Go package for the list.
// Each item is a variable of the type Item, and the function All returns
// every item. Code outside the package cannot make an Item other than the
// zero value, so it can use only the items of the list. Each enum is a Go
// type with a constant for each value.
func (l *list) goFiles() (outputs, error) {
	pkg := l.name()
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by tools/defgen from %s. DO NOT EDIT.\n\n", l.path)
	fmt.Fprintf(&b, "// Package %s holds the items of a list.\npackage %s\n\n", pkg, pkg)
	b.WriteString("// Item is one item of the list. Code outside this package can make only the\n")
	b.WriteString("// zero value, which is not an item of the list.\n")
	b.WriteString("type Item struct {\n\tf fields\n}\n\n")
	b.WriteString("type fields struct {\n")
	for _, f := range l.fields {
		fmt.Fprintf(&b, "\t%s %s\n", goName(f.name), f.goType())
	}
	b.WriteString("}\n")
	for _, f := range l.fields {
		id := goName(f.name)
		if f.kind == stringsField {
			fmt.Fprintf(&b, "\n// %s returns a copy of the field %s of the item.\nfunc (i Item) %s() []string { return append([]string(nil), i.f.%s...) }\n", id, f.name, id, id)
			continue
		}
		fmt.Fprintf(&b, "\n// %s returns the field %s of the item.\nfunc (i Item) %s() %s { return i.f.%s }\n", id, f.name, id, f.goType(), id)
	}
	for _, e := range l.enums() {
		t := enumType(e)
		fmt.Fprintf(&b, "\n// %s is a value of the enum %s.\n// The zero value is not one of the values.\ntype %s int32\n", t, e.FullName(), t)
		fmt.Fprintf(&b, "\n// The values of %s.\nconst (\n", t)
		for _, ev := range enumValues(e) {
			fmt.Fprintf(&b, "\t%s %s = %d\n", enumConst(ev), t, ev.Number())
		}
		b.WriteString(")\n")
		fmt.Fprintf(&b, "\n// String returns the name of the value in the table, or \"\" for a number that\n// is not a value.\nfunc (v %s) String() string {\n\tswitch v {\n", t)
		for _, ev := range enumValues(e) {
			fmt.Fprintf(&b, "\tcase %s:\n\t\treturn %s\n", enumConst(ev), strconv.Quote(shortName(ev)))
		}
		b.WriteString("\t}\n\treturn \"\"\n}\n")
	}
	b.WriteString("\n// All returns every item, in the order of the list.\nfunc All() []Item {\n\treturn []Item{")
	for i, item := range l.items {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(goName(item[0].str))
	}
	b.WriteString("}\n}\n")
	b.WriteString("\n// The items of the list, in the order of the list.\nvar (\n")
	for _, item := range l.items {
		fmt.Fprintf(&b, "\t%s = Item{f: fields{", goName(item[0].str))
		for j, v := range item {
			fmt.Fprintf(&b, "%s: %s, ", goName(l.fields[j].name), v.goValue())
		}
		b.WriteString("}}\n")
	}
	b.WriteString(")\n")
	src, err := formatGo(l.path, b.Bytes())
	if err != nil {
		return nil, err
	}
	return outputs{path.Join(listGoDir, pkg, "zz_generated.go"): src}, nil
}

// formatGo formats the Go code that defgen makes from the list at p.
func formatGo(p string, src []byte) ([]byte, error) {
	out, err := format.Source(src)
	if err != nil {
		return nil, fmt.Errorf("format the Go code for %s: %w", p, err)
	}
	return out, nil
}

// goType returns the Go type of the field.
func (f field) goType() string {
	switch f.kind {
	case enumField:
		return enumType(f.enum)
	case stringsField:
		return "[]string"
	case stringField:
	}
	return "string"
}

// goValue returns the Go expression for the value.
func (v value) goValue() string {
	switch {
	case v.enum != nil:
		return enumConst(v.enum)
	case v.strs == nil:
		return strconv.Quote(v.str)
	case len(v.strs) == 0:
		return "nil"
	}
	quoted := make([]string, len(v.strs))
	for i, s := range v.strs {
		quoted[i] = strconv.Quote(s)
	}
	return "[]string{" + strings.Join(quoted, ", ") + "}"
}
