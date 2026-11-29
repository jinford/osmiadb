package lists

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	// The schemas of the definition files import google/rpc/code.proto. This
	// package registers that file in protoregistry.GlobalFiles.
	_ "google.golang.org/genproto/googleapis/rpc/code"
)

// protoDir holds the schemas of the definition files. An import in a schema
// is a path from this directory.
const protoDir = "proto"

// definition is a definition file that has been read with its schema.
type definition struct {
	path string
	msg  protoreflect.Message
	// starts maps the name of each repeated field of the message to the line
	// of each of its items, in the order of the file.
	starts map[string][]int
}

// itemStart matches the line that starts an item of a repeated field at the
// top level of a definition file.
var itemStart = regexp.MustCompile(`^([a-z][a-z0-9_]*)\s*\{`)

// readDefinition reads the definition file at the slash-separated path rel
// under root. The comments "# proto-file:" and "# proto-message:" at the top
// of the file name its schema, which readDefinition compiles from protoDir.
func readDefinition(root, rel string) (*definition, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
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
	compiler := protocompile.Compiler{
		Resolver: protocompile.CompositeResolver{
			&protocompile.SourceResolver{ImportPaths: []string{filepath.Join(root, protoDir)}},
			protocompile.ResolverFunc(func(p string) (protocompile.SearchResult, error) {
				fd, err := protoregistry.GlobalFiles.FindFileByPath(p)
				return protocompile.SearchResult{Desc: fd}, err
			}),
		},
	}
	files, err := compiler.Compile(context.Background(), file)
	if err != nil {
		return nil, fmt.Errorf("%s: compile the schema %s: %w", rel, file, err)
	}
	md := files[0].Messages().ByName(protoreflect.FullName(message).Name())
	if md == nil || md.FullName() != protoreflect.FullName(message) {
		return nil, fmt.Errorf("%s: the schema file %s has no message %s", rel, file, message)
	}
	msg := dynamicpb.NewMessage(md)
	if err := prototext.Unmarshal(data, msg); err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	d := &definition{path: rel, msg: msg, starts: map[string][]int{}}
	for i, line := range strings.Split(string(data), "\n") {
		if m := itemStart.FindStringSubmatch(line); m != nil {
			d.starts[m[1]] = append(d.starts[m[1]], i+1)
		}
	}
	return d, nil
}

// items returns the items of the repeated message field name, and the line
// where each item starts.
func (d *definition) items(name string) ([]protoreflect.Message, []int, error) {
	f := d.msg.Descriptor().Fields().ByName(protoreflect.Name(name))
	if f == nil || !f.IsList() || f.Kind() != protoreflect.MessageKind {
		return nil, nil, fmt.Errorf("%s: the message %s has no repeated message field %s", d.path, d.msg.Descriptor().FullName(), name)
	}
	l := d.msg.Get(f).List()
	lines := d.starts[name]
	if len(lines) != l.Len() {
		return nil, nil, fmt.Errorf("%s: found %d lines that start an item of %s, but the field has %d items; start each item on its own line, at the top level", d.path, len(lines), name, l.Len())
	}
	out := make([]protoreflect.Message, l.Len())
	for i := range l.Len() {
		out[i] = l.Get(i).Message()
	}
	return out, lines, nil
}

// text returns the value of a field of an item as text. An enum gives the
// name of its value, and a repeated field gives its values.
func text(m protoreflect.Message, name string) []string {
	f := m.Descriptor().Fields().ByName(protoreflect.Name(name))
	if f == nil {
		return nil
	}
	one := func(v protoreflect.Value) string {
		if f.Kind() == protoreflect.EnumKind {
			if ev := f.Enum().Values().ByNumber(v.Enum()); ev != nil {
				return string(ev.Name())
			}
		}
		return v.String()
	}
	if f.IsList() {
		l := m.Get(f).List()
		out := make([]string, l.Len())
		for i := range l.Len() {
			out[i] = one(l.Get(i))
		}
		return out
	}
	return []string{one(m.Get(f))}
}

// one returns the value of a field that is not repeated.
func one(m protoreflect.Message, name string) string {
	if v := text(m, name); len(v) == 1 {
		return v[0]
	}
	return ""
}

// reasonsFile is the definition file of the errors that the server returns.
const reasonsFile = "defs/reasons.txtpb"

// errorList adds the errors and the fields of their metadata from the
// definition file. An error with no reason is a gRPC code that identifies an
// error by itself.
func errorList(x *extraction) {
	d, err := readDefinition(x.docs.root, reasonsFile)
	if err != nil {
		x.fail(err)
		return
	}
	errs, lines, err := d.items("errors")
	if err != nil {
		x.fail(err)
		return
	}
	for i, e := range errs {
		reason, code := one(e, "name"), one(e, "code")
		if reason == "" {
			x.addAt(d.path, lines[i], "grpc_code", code)
			continue
		}
		x.addAt(d.path, lines[i], "reason", reason, Attr{"code", code})
	}
	fields, lines, err := d.items("metadata_fields")
	if err != nil {
		x.fail(err)
		return
	}
	for i, f := range fields {
		key := one(f, "name")
		reasons := text(f, "reasons")
		if len(reasons) == 0 {
			reasons = []string{one(f, "errors_with_field")}
		}
		x.addAt(d.path, lines[i], "metadata", key, Attr{"reasons", join(reasons)})
		for _, v := range text(f, "values") {
			x.addAt(d.path, lines[i], "metadata_value", key+"="+v)
		}
	}
}
