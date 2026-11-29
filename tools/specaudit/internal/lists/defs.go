package lists

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// schemaDir holds the schemas of the definition files.
const schemaDir = "proto"

// defItem is one item of a definition file.
type defItem struct {
	// fields maps the name of each field of the item to its value.
	fields map[string]string
	// line is the line of the field "name" of the item.
	line int
}

func (it defItem) name() string { return it.fields["name"] }

// readDef reads the items of the definition file at the slash-separated path
// rel under root. The comments "# proto-file:" and "# proto-message:" at the
// top of the file name its schema. An item is a message whose fields are
// strings, and the first field of an item is "name".
func readDef(root, rel string) ([]defItem, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
	md, err := defSchema(root, rel, data)
	if err != nil {
		return nil, err
	}
	fields := md.Fields()
	if fields.Len() != 1 || !fields.Get(0).IsList() || fields.Get(0).Kind() != protoreflect.MessageKind {
		return nil, fmt.Errorf("%s: the message %s must have exactly one field, a repeated message that holds the items", rel, md.FullName())
	}
	msg := dynamicpb.NewMessage(md)
	if err := prototext.Unmarshal(data, msg); err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	itemFields := fields.Get(0).Message().Fields()
	if itemFields.Len() == 0 || itemFields.Get(0).Name() != "name" || itemFields.Get(0).Kind() != protoreflect.StringKind {
		return nil, fmt.Errorf("%s: the first field of the message %s must be \"string name\"", rel, fields.Get(0).Message().FullName())
	}
	lines := strings.Split(string(data), "\n")
	next := 0 // the index of the line after the name of the last item
	var out []defItem
	values := msg.Get(fields.Get(0)).List()
	for i := range values.Len() {
		item := values.Get(i).Message()
		it := defItem{fields: map[string]string{}}
		for j := range itemFields.Len() {
			f := itemFields.Get(j)
			if f.Kind() != protoreflect.StringKind || f.Cardinality() == protoreflect.Repeated {
				return nil, fmt.Errorf("%s: the field %s must be a string", rel, f.FullName())
			}
			it.fields[string(f.Name())] = item.Get(f).String()
		}
		if it.name() == "" {
			return nil, fmt.Errorf("%s: item %d has an empty name", rel, i+1)
		}
		for next < len(lines) && !isNameLine(lines[next], it.name()) {
			next++
		}
		if next == len(lines) {
			return nil, fmt.Errorf("%s: item %d: the name %q is not on a line of its own in the form name: %q", rel, i+1, it.name(), it.name())
		}
		next++
		it.line = next
		out = append(out, it)
	}
	return out, nil
}

// nameLineRE matches a line that holds only the field "name" of an item.
var nameLineRE = regexp.MustCompile(`^\s*name:\s*(".*")\s*$`)

// isNameLine reports whether the line holds only the field "name" with the
// value name.
func isNameLine(line, name string) bool {
	m := nameLineRE.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	v, err := strconv.Unquote(m[1])
	return err == nil && v == name
}

// defSchema returns the message that the header comments of a definition
// file name. It compiles the schema from the source under schemaDir.
func defSchema(root, rel string, data []byte) (protoreflect.MessageDescriptor, error) {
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
		return nil, fmt.Errorf("%s: the file must begin with the comments \"# proto-file: <file>\" and \"# proto-message: <message>\"", rel)
	}
	c := protocompile.Compiler{Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
		ImportPaths: []string{filepath.Join(root, schemaDir)},
	})}
	files, err := c.Compile(context.Background(), path.Clean(file))
	if err != nil {
		return nil, fmt.Errorf("%s: compile the schema %s: %w", rel, file, err)
	}
	md := files[0].Messages().ByName(protoreflect.FullName(message).Name())
	if md == nil || md.FullName() != protoreflect.FullName(message) {
		return nil, fmt.Errorf("%s: the schema file %s has no message %s", rel, file, message)
	}
	return md, nil
}
