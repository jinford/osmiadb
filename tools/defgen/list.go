package main

import (
	"bytes"
	"fmt"
	"go/format"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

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

// list is a list that defgen has read and checked.
type list struct {
	path string // the slash-separated path of the .txtpb file from the root
	table
	// parts holds the other tables that the list gives, by their names. The
	// source of a range of one of them is "<path>#<name>".
	parts map[string]table
	code  []byte // the Go code of the package of the list, before gofmt
}

// table is a table of a list, without its header row.
type table struct {
	columns int        // the number of columns
	rows    [][]string // the Markdown cells of each row
}

// listReader reads the items of a list from data, after it checks that md,
// the message that the file names, has the shape that the reader needs.
type listReader func(p string, md protoreflect.MessageDescriptor, data []byte) (*list, error)

// listReaders holds the readers of the lists that need more than a table of
// strings. Every other list is read by readTable.
var listReaders = map[string]listReader{
	"events": readEvents,
}

var (
	// listNameRE matches the name of a list. The name is also the name of a
	// Go package.
	listNameRE = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	// itemNameRE matches the name of an item. Each part between the
	// separators becomes one word of a Go identifier.
	itemNameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*([._-][A-Za-z0-9]+)*$`)
)

// readLists reads and checks every list in defsDir. It compiles the schemas
// with "buf build" into tmp.
func readLists(tmp string) (map[string]*list, error) {
	paths, err := filepath.Glob(filepath.Join(defsDir, "*.txtpb"))
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	files, err := buildSchemas(tmp)
	if err != nil {
		return nil, err
	}
	lists := map[string]*list{}
	for _, p := range paths {
		l, err := readList(filepath.ToSlash(p), files)
		if err != nil {
			return nil, err
		}
		lists[l.path] = l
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

// readList reads the list in the .txtpb file at p. The header comments of
// the file name the schema.
func readList(p string, files *protoregistry.Files) (*list, error) {
	name := strings.TrimSuffix(path.Base(p), ".txtpb")
	if !listNameRE.MatchString(name) {
		return nil, fmt.Errorf("%s: the name of a list must be lowercase letters and digits, because it is the name of a Go package", p)
	}
	data, err := os.ReadFile(filepath.FromSlash(p))
	if err != nil {
		return nil, err
	}
	md, err := schema(p, data, files)
	if err != nil {
		return nil, err
	}
	read, ok := listReaders[name]
	if !ok {
		read = readTable
	}
	return read(p, md, data)
}

// unmarshal reads data as a message of md.
func unmarshal(p string, md protoreflect.MessageDescriptor, data []byte) (protoreflect.Message, error) {
	msg := dynamicpb.NewMessage(md)
	if err := (prototext.UnmarshalOptions{}).Unmarshal(data, msg); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return msg, nil
}

// readTable reads a list whose items are rows of strings. Its Go package has
// one variable for each item.
func readTable(p string, md protoreflect.MessageDescriptor, data []byte) (*list, error) {
	itemsField, err := checkShape(md)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	msg, err := unmarshal(p, md, data)
	if err != nil {
		return nil, err
	}
	itemFields := itemsField.Message().Fields()
	var fields []string
	for i := range itemFields.Len() {
		fields = append(fields, string(itemFields.Get(i).Name()))
	}
	var items [][]string
	values := msg.Get(itemsField).List()
	for i := range values.Len() {
		item := values.Get(i).Message()
		row := make([]string, itemFields.Len())
		for j := range itemFields.Len() {
			v := item.Get(itemFields.Get(j)).String()
			if err := checkOneLine(p, i, fields[j], v); err != nil {
				return nil, err
			}
			row[j] = v
		}
		items = append(items, row)
	}
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = item[0]
	}
	if err := checkNames(p, names, map[string]string{"Item": "the type Item"}); err != nil {
		return nil, err
	}
	l := &list{path: p, table: table{columns: len(fields)}, code: tableCode(p, fields, items)}
	for _, item := range items {
		row := make([]string, len(item))
		for j, v := range item {
			v = escapeCell(v)
			if j == 0 {
				v = "`" + v + "`"
			}
			row[j] = v
		}
		l.rows = append(l.rows, row)
	}
	return l, nil
}

// checkOneLine checks that the value v of a field of item i has no line
// break.
func checkOneLine(p string, i int, field, v string) error {
	if strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("%s: item %d: the field %s has a line break, but an item must fit in one row of a table", p, i+1, field)
	}
	return nil
}

// escapeCell escapes the text of a cell of a table.
func escapeCell(v string) string {
	return strings.ReplaceAll(v, "|", `\|`)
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

// checkShape checks that md has the shape of a list, and returns the field
// that holds the items. A list has one field, a repeated message. The first
// field of an item is "string name". Every field of an item is a string,
// because each field fills one cell of a table.
func checkShape(md protoreflect.MessageDescriptor) (protoreflect.FieldDescriptor, error) {
	fields := md.Fields()
	if fields.Len() != 1 || !fields.Get(0).IsList() || fields.Get(0).Kind() != protoreflect.MessageKind {
		return nil, fmt.Errorf("the message %s must have exactly one field, a repeated message that holds the items", md.FullName())
	}
	item := fields.Get(0).Message()
	itemFields := item.Fields()
	if itemFields.Len() == 0 || itemFields.Get(0).Name() != "name" {
		return nil, fmt.Errorf("the first field of the message %s must be \"string name\"", item.FullName())
	}
	for i := range itemFields.Len() {
		f := itemFields.Get(i)
		if f.Kind() != protoreflect.StringKind || f.Cardinality() == protoreflect.Repeated {
			return nil, fmt.Errorf("the field %s must be a string, because it fills one cell of a table", f.FullName())
		}
	}
	return fields.Get(0), nil
}

// checkNames checks that the names of the items are valid and unique, and
// that they give distinct Go identifiers. reserved maps each identifier that
// the Go package of the list declares to what declares it.
func checkNames(p string, names []string, reserved map[string]string) error {
	seen := map[string]bool{}
	idents := maps.Clone(reserved)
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

// tableCode returns the Go code of the package of a list of rows. Each item
// is a variable of the type Item. Code outside the package cannot make an
// Item other than the zero value, so it can use only the items of the list.
func tableCode(p string, fields []string, items [][]string) []byte {
	pkg := strings.TrimSuffix(path.Base(p), ".txtpb")
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by tools/defgen from %s. DO NOT EDIT.\n\n", p)
	fmt.Fprintf(&b, "// Package %s holds the items of a list.\npackage %s\n\n", pkg, pkg)
	b.WriteString("// Item is one item of the list. Code outside this package can make only the\n")
	b.WriteString("// zero value, which is not an item of the list.\n")
	b.WriteString("type Item struct {\n\tf fields\n}\n\n")
	b.WriteString("type fields struct {\n")
	for _, f := range fields {
		fmt.Fprintf(&b, "\t%s string\n", goName(f))
	}
	b.WriteString("}\n")
	for _, f := range fields {
		id := goName(f)
		fmt.Fprintf(&b, "\n// %s returns the field %s of the item.\nfunc (i Item) %s() string { return i.f.%s }\n", id, f, id, id)
	}
	b.WriteString("\n// The items of the list, in the order of the list.\nvar (\n")
	for _, item := range items {
		fmt.Fprintf(&b, "\t%s = Item{f: fields{", goName(item[0]))
		for j, v := range item {
			fmt.Fprintf(&b, "%s: %s, ", goName(fields[j]), strconv.Quote(v))
		}
		b.WriteString("}}\n")
	}
	b.WriteString(")\n")
	return b.Bytes()
}

// goFile returns the path and the content of the Go package for the list.
func (l *list) goFile() (string, []byte, error) {
	src, err := format.Source(l.code)
	if err != nil {
		return "", nil, fmt.Errorf("format the Go code for %s: %w", l.path, err)
	}
	pkg := strings.TrimSuffix(path.Base(l.path), ".txtpb")
	return path.Join(listGoDir, pkg, "zz_generated.go"), src, nil
}
