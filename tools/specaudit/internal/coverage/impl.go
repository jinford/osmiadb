package coverage

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/osmiadb/osmia/tools/specaudit/internal/lists"
)

// The packages that the check reads, relative to the module path of the
// root, and the packages outside the module that it knows.
const (
	genDefsDir     = "/internal/gen/defs/"
	protoDir       = "/api/go/osmia/v1"
	connectDir     = "/api/go/osmia/v1/osmiav1connect"
	conformanceDir = "/test/conformance"

	connectPath    = "connectrpc.com/connect/v2"
	errdetailsPath = "google.golang.org/genproto/googleapis/rpc/errdetails"
	slogPath       = "log/slog"
	logPath        = "log"
)

// codeUnimplemented is the number of the gRPC code UNIMPLEMENTED.
const codeUnimplemented = 12

// Implementation holds what the implementation has: the list items that it
// uses, and the places where it can return something that no list has.
type Implementation struct {
	// Module is the module path of the root.
	Module string
	// used holds the items that non-generated code uses.
	used map[Key]bool
	// unresolved maps an item to the reason why the check found no
	// generated identifier for it.
	unresolved map[Key]string
	// supported holds the kinds that the check can find in the code.
	supported map[string]bool
	// Reverse holds the places where the implementation can return a
	// reason, an event, or an RPC field that no list has.
	Reverse []string
	// Unimplemented holds the places that return UNIMPLEMENTED.
	Unimplemented []string
}

// Load reads the Go packages under cmd/ and internal/ of the root, with
// their non-generated, non-test files, and the generated packages of the
// lists. It finds which of items the code uses, and where the code can
// return something that no list has. It fails when a package does not load.
func Load(root string, items []lists.Item) (*Implementation, error) {
	mod, err := modulePath(root)
	if err != nil {
		return nil, err
	}
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax |
			packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports,
		Dir: root,
	}
	pkgs, err := packages.Load(cfg, "./cmd/...", "./internal/...", mod+protoDir+"/...")
	if err != nil {
		return nil, fmt.Errorf("load the Go packages: %w", err)
	}
	var errs []error
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			errs = append(errs, fmt.Errorf("%s: %s", p.PkgPath, e.Msg))
		}
	})
	if len(errs) > 0 {
		return nil, fmt.Errorf("load the Go packages: %w", errors.Join(errs...))
	}
	a := &analysis{
		impl: &Implementation{
			Module:     mod,
			used:       map[Key]bool{},
			unresolved: map[Key]string{},
			supported:  map[string]bool{},
		},
		byPath:  map[string]*packages.Package{},
		usedObj: map[types.Object]bool{},
		targets: map[Key][]types.Object{},
		genKeys: map[string]map[string][]Key{},

		valueFields:  map[Key]types.Object{},
		constantArgs: map[types.Object]map[string]bool{},
	}
	for _, p := range pkgs {
		a.byPath[p.PkgPath] = p
		a.fset = p.Fset
	}
	a.collect(pkgs)
	a.resolve(items)
	a.throughGenerated()
	a.judgeUses(items)
	a.reverseFields(items)
	return a.impl, nil
}

// modulePath reads the module path from the go.mod file of the root.
func modulePath(root string) (string, error) {
	p := filepath.Join(root, "go.mod")
	data, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("read the module path: %w", err)
	}
	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`), nil
		}
	}
	return "", fmt.Errorf("%s has no module line", p)
}

type analysis struct {
	impl   *Implementation
	byPath map[string]*packages.Package
	fset   *token.FileSet
	// usedObj holds the objects that non-generated code uses.
	usedObj map[types.Object]bool
	// literals holds the string constants of non-generated code.
	literals []string
	// types holds the named types that non-generated code declares.
	types []*types.TypeName
	// targets maps an item to the generated objects that implement it. The
	// code uses the item when it uses one of them.
	targets map[Key][]types.Object
	// genKeys maps a generated package to the items that it holds, by the
	// name of each item.
	genKeys map[string]map[string][]Key
	// valueFields maps a metadata value to the generated identifier of its
	// field.
	valueFields map[Key]types.Object
	// constantArgs maps an object that an argument of a call of
	// non-generated code names to the string constants of the other
	// arguments of the same call.
	constantArgs map[types.Object]map[string]bool
	// syntaxTables and syntaxErr are what the check read from the parser.
	syntaxTables *syntaxTables
	syntaxErr    error
}

// isOwn tells whether a package is under cmd/ or internal/ of the module.
func (a *analysis) isOwn(path string) bool {
	for _, dir := range []string{"/cmd", "/internal"} {
		p := a.impl.Module + dir
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

// collect reads the non-generated files of the own packages.
func (a *analysis) collect(pkgs []*packages.Package) {
	for _, p := range pkgs {
		if !a.isOwn(p.PkgPath) {
			continue
		}
		files := map[*token.File]bool{}
		for _, f := range p.Syntax {
			if ast.IsGenerated(f) {
				continue
			}
			files[p.Fset.File(f.Pos())] = true
			a.inspect(p, f)
		}
		inOwnFile := func(pos token.Pos) bool { return files[p.Fset.File(pos)] }
		// A package does not use its own identifiers: the parser declares
		// the kinds of the statements, and recognizing a statement is not
		// running it.
		for id, obj := range p.TypesInfo.Uses {
			if inOwnFile(id.Pos()) && obj.Pkg() != p.Types {
				a.usedObj[obj] = true
			}
		}
		for id, obj := range p.TypesInfo.Defs {
			if tn, ok := obj.(*types.TypeName); ok && inOwnFile(id.Pos()) && !tn.IsAlias() {
				a.types = append(a.types, tn)
			}
		}
	}
}

// inspect reads the string constants of a file, and finds the places where
// it can return something that no list has.
func (a *analysis) inspect(p *packages.Package, f *ast.File) {
	info := p.TypesInfo
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BasicLit:
			if n.Kind == token.STRING {
				if s, err := strconv.Unquote(n.Value); err == nil {
					a.literals = append(a.literals, s)
				}
			}
		case *ast.CallExpr:
			a.recordConstantArgs(info, n)
			a.inspectCall(info, n)
		case *ast.CompositeLit:
			if !isNamed(info.TypeOf(n), errdetailsPath, "ErrorInfo") {
				return true
			}
			for _, e := range n.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Reason" && isConstant(info, kv.Value) {
					a.reverse(kv.Pos(), "sets the reason of an ErrorInfo to the constant %s; take the reason from an error of the generated list", types.ExprString(kv.Value))
				}
			}
		case *ast.AssignStmt:
			for i, lhs := range n.Lhs {
				sel, ok := lhs.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Reason" || i >= len(n.Rhs) || !isNamed(info.TypeOf(sel.X), errdetailsPath, "ErrorInfo") {
					continue
				}
				if isConstant(info, n.Rhs[i]) {
					a.reverse(n.Pos(), "sets the reason of an ErrorInfo to the constant %s; take the reason from an error of the generated list", types.ExprString(n.Rhs[i]))
				}
			}
		}
		return true
	})
}

// logMethods are the functions and methods of log/slog that write a line at
// a fixed level of info or higher.
var logMethods = []string{"Info", "Warn", "Error", "InfoContext", "WarnContext", "ErrorContext"}

func (a *analysis) inspectCall(info *types.Info, call *ast.CallExpr) {
	fn, ok := typeutil.Callee(info, call).(*types.Func)
	if !ok || fn.Pkg() == nil {
		return
	}
	name := fn.Name()
	switch fn.Pkg().Path() {
	case connectPath:
		if name != "NewError" || len(call.Args) == 0 {
			return
		}
		tv := info.Types[call.Args[0]]
		if tv.Value == nil {
			return
		}
		if code, ok := constant.Uint64Val(tv.Value); ok && code == codeUnimplemented {
			a.impl.Unimplemented = append(a.impl.Unimplemented, a.fset.Position(call.Pos()).String())
			return
		}
		a.reverse(call.Pos(), "passes the constant gRPC code %s to connect.NewError; take the code from an error of the generated list", types.ExprString(call.Args[0]))
	case slogPath:
		if slices.Contains(logMethods, name) {
			a.reverse(call.Pos(), "calls slog %s, which writes a line at a fixed level of info or higher without an event; write the line with a generated event", name)
			return
		}
		// The level is the second argument of Log, LogAttrs, and NewRecord.
		if (name == "Log" || name == "LogAttrs" || name == "NewRecord") && len(call.Args) > 1 {
			if tv := info.Types[call.Args[1]]; tv.Value != nil {
				if level, ok := constant.Int64Val(tv.Value); ok && level >= 0 {
					a.reverse(call.Pos(), "calls slog %s with the constant level %s, which is info or higher and has no event; write the line with a generated event", name, types.ExprString(call.Args[1]))
				}
			}
		}
	case logPath:
		if strings.HasPrefix(name, "Print") || strings.HasPrefix(name, "Fatal") || strings.HasPrefix(name, "Panic") {
			a.reverse(call.Pos(), "calls log %s, which writes a line without a level and an event; write the line with a generated event", name)
		}
	}
}

func (a *analysis) reverse(pos token.Pos, format string, args ...any) {
	a.impl.Reverse = append(a.impl.Reverse, a.fset.Position(pos).String()+": "+fmt.Sprintf(format, args...))
}

func isConstant(info *types.Info, e ast.Expr) bool {
	return info.Types[e].Value != nil
}

// isNamed tells whether t, or the type that t points to, is the named type
// path.name.
func isNamed(t types.Type, path, name string) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == path && n.Obj().Name() == name
}

// resolve finds the generated objects of each item of a kind that the check
// supports.
func (a *analysis) resolve(items []lists.Item) {
	for kind := range resolvers {
		a.impl.supported[kind] = true
	}
	for _, it := range items {
		r, ok := resolvers[it.Kind]
		if !ok {
			continue
		}
		k := Key{it.Kind, it.Name}
		objs, err := r(a, it)
		if err != nil {
			a.impl.unresolved[k] = err.Error()
			continue
		}
		a.targets[k] = objs
	}
}

// judgeUses marks the items whose generated objects the code uses. A message
// or a field is also used when it belongs to the request or the response of
// an implemented RPC, so the RPCs are judged first.
func (a *analysis) judgeUses(items []lists.Item) {
	rpcMessages := map[string]bool{}
	for _, it := range items {
		if it.Kind != "rpc" {
			continue
		}
		k := Key{it.Kind, it.Name}
		a.impl.used[k] = a.rpcImplemented(it)
		if !a.impl.used[k] {
			continue
		}
		for _, at := range it.Attrs {
			if at.Key == "request" || at.Key == "response" {
				rpcMessages[strings.TrimPrefix(at.Value, "stream ")] = true
			}
		}
	}
	usesTarget := func(k Key) bool {
		return slices.ContainsFunc(a.targets[k], func(o types.Object) bool { return a.usedObj[o] })
	}
	for _, it := range items {
		k := Key{it.Kind, it.Name}
		switch it.Kind {
		case "rpc":
		case "message":
			a.impl.used[k] = rpcMessages[it.Name] || usesTarget(k)
		case "field":
			msg, _, _ := cutLast(it.Name)
			a.impl.used[k] = rpcMessages[msg] || usesTarget(k)
		case "endpoint":
			if strings.HasPrefix(it.Name, "/") {
				a.impl.used[k] = slices.ContainsFunc(a.literals, func(s string) bool {
					return s == it.Name || strings.HasSuffix(s, " "+it.Name)
				})
				continue
			}
			a.impl.used[k] = usesTarget(k)
		case "metadata_value":
			a.impl.used[k] = a.metadataValueUsed(k)
		default:
			a.impl.used[k] = usesTarget(k)
		}
	}
}

// throughGenerated adds to the objects of an item each generated function
// of the generated packages of the lists that reaches that item and no
// other one. A function reaches an item when its body uses an object of the
// item, has a string constant that is the name of the item, or calls a
// generated function of the same package that reaches the item. Code that
// calls such a function, such as the function that registers one metric,
// uses the item through generated code. A function that reaches several
// items, such as one that returns every item of a list, does not use any of
// them.
func (a *analysis) throughGenerated() {
	owner := map[types.Object][]Key{}
	for k, objs := range a.targets {
		for _, o := range objs {
			owner[o] = append(owner[o], k)
		}
	}
	reach := map[*types.Func]map[Key]bool{}
	calls := map[*types.Func][]*types.Func{}
	for path, names := range a.genKeys {
		p := a.byPath[path]
		for _, f := range p.Syntax {
			if !ast.IsGenerated(f) {
				continue
			}
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				fn, ok := p.TypesInfo.Defs[fd.Name].(*types.Func)
				if !ok {
					continue
				}
				r := map[Key]bool{}
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					switch n := n.(type) {
					case *ast.Ident:
						obj := p.TypesInfo.Uses[n]
						for _, k := range owner[obj] {
							r[k] = true
						}
						if g, ok := obj.(*types.Func); ok && g.Pkg() == p.Types {
							calls[fn] = append(calls[fn], g)
						}
					case *ast.BasicLit:
						if v, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil {
							for _, k := range names[v] {
								r[k] = true
							}
						}
					}
					return true
				})
				reach[fn] = r
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for fn, callees := range calls {
			for _, g := range callees {
				for k := range reach[g] {
					if !reach[fn][k] {
						reach[fn][k] = true
						changed = true
					}
				}
			}
		}
	}
	for fn, r := range reach {
		if len(r) != 1 {
			continue
		}
		for k := range r {
			if !slices.Contains(a.targets[k], types.Object(fn)) {
				a.targets[k] = append(a.targets[k], fn)
			}
		}
	}
}

// resolvers find the generated objects of the items of each kind.
var resolvers = map[string]func(*analysis, lists.Item) ([]types.Object, error){
	"reason":           genVar("reasons", func(n string) string { return goName(n) }),
	"grpc_code":        genVar("reasons", func(n string) string { return goName(n) }),
	"metadata":         genVar("reasons", func(n string) string { return "Metadata" + camelName(n) }),
	"event":            genVar("events", func(n string) string { return goName(n) }),
	"metric":           genVar("metrics", func(n string) string { return goName(n) }),
	"server_flag":      genVar("serverflags", func(n string) string { return goName(strings.TrimPrefix(n, "--")) }),
	"server_exit_code": genVar("serverexitcodes", func(n string) string { return "Code" + n }),
	"auth_failure":     genVar("authfailures", func(n string) string { return goName(n) }),
	"rpc":              resolveRPC,
	"field":            resolveField,
	"enum_value":       resolveEnumValue,
	"endpoint":         resolveEndpoint,
	"service":          resolveService,
	"message":          resolveMessage,
	"statement":        resolveStatement,
	"type":             resolveType,
	"operator":         resolveOperator,
	"metadata_value":   resolveMetadataValue,
}

// resolveService resolves a service to the generated function that registers
// its handler.
func resolveService(a *analysis, it lists.Item) ([]types.Object, error) {
	obj, err := a.lookup(a.impl.Module+connectDir, "Register"+it.Name+"Handler")
	if err != nil {
		return nil, err
	}
	return []types.Object{obj}, nil
}

// resolveMessage resolves a message to its Go type, and the Go fields and the
// getters of its fields.
func resolveMessage(a *analysis, it lists.Item) ([]types.Object, error) {
	fields, err := a.messageFields(it.Name)
	if err != nil {
		return nil, err
	}
	objs := []types.Object{a.byPath[a.impl.Module+protoDir].Types.Scope().Lookup(strings.ReplaceAll(it.Name, ".", "_"))}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		objs = append(objs, fields[name]...)
	}
	return objs, nil
}

// genVar resolves an item to the object that ident names in the generated
// package of the list.
func genVar(pkg string, ident func(string) string) func(*analysis, lists.Item) ([]types.Object, error) {
	return func(a *analysis, it lists.Item) ([]types.Object, error) {
		path := a.impl.Module + genDefsDir + pkg
		obj, err := a.lookup(path, ident(it.Name))
		if err != nil {
			return nil, err
		}
		if a.genKeys[path] == nil {
			a.genKeys[path] = map[string][]Key{}
		}
		a.genKeys[path][it.Name] = append(a.genKeys[path][it.Name], Key{it.Kind, it.Name})
		return []types.Object{obj}, nil
	}
}

func (a *analysis) pkg(path string) (*types.Package, error) {
	p, ok := a.byPath[path]
	if !ok || p.Types == nil {
		return nil, fmt.Errorf("the package %s does not exist", path)
	}
	return p.Types, nil
}

func (a *analysis) lookup(path, name string) (types.Object, error) {
	p, err := a.pkg(path)
	if err != nil {
		return nil, err
	}
	obj := p.Scope().Lookup(name)
	if obj == nil {
		return nil, fmt.Errorf("the package %s has no identifier %s", path, name)
	}
	return obj, nil
}

// resolveRPC resolves an RPC to the method of the handler interface of its
// service.
func resolveRPC(a *analysis, it lists.Item) ([]types.Object, error) {
	iface, method, err := a.rpcMethod(it)
	if err != nil {
		return nil, err
	}
	obj, _, _ := types.LookupFieldOrMethod(iface, false, nil, method)
	if obj == nil {
		return nil, fmt.Errorf("the handler interface %s has no method %s", iface, method)
	}
	return []types.Object{obj}, nil
}

// rpcMethod returns the handler interface of the service of an RPC, and the
// name of its method.
func (a *analysis) rpcMethod(it lists.Item) (*types.Named, string, error) {
	service, method, ok := strings.Cut(it.Name, ".")
	if !ok {
		return nil, "", fmt.Errorf("the RPC %q has no service", it.Name)
	}
	obj, err := a.lookup(a.impl.Module+connectDir, service+"Handler")
	if err != nil {
		return nil, "", err
	}
	named, ok := obj.Type().(*types.Named)
	if !ok || !types.IsInterface(named) {
		return nil, "", fmt.Errorf("%s is not an interface", obj)
	}
	return named, method, nil
}

// rpcImplemented tells whether a type of the non-generated code implements
// the handler interface of the service of an RPC, with a method that does not
// come from the embedded Unimplemented handler.
func (a *analysis) rpcImplemented(it lists.Item) bool {
	iface, method, err := a.rpcMethod(it)
	if err != nil {
		return false
	}
	connect := iface.Obj().Pkg()
	for _, tn := range a.types {
		ptr := types.NewPointer(tn.Type())
		if !types.Implements(ptr, iface.Underlying().(*types.Interface)) {
			continue
		}
		obj, _, _ := types.LookupFieldOrMethod(ptr, true, tn.Pkg(), method)
		if obj != nil && obj.Pkg() != connect {
			return true
		}
	}
	return false
}

// resolveEndpoint resolves an endpoint that is not a path to the generated
// functions that register the handlers of the services. Such an endpoint is
// the one that serves the RPCs. The check finds an endpoint that is a path
// as a string constant of the code.
func resolveEndpoint(a *analysis, it lists.Item) ([]types.Object, error) {
	if strings.HasPrefix(it.Name, "/") {
		return nil, nil
	}
	p, err := a.pkg(a.impl.Module + connectDir)
	if err != nil {
		return nil, err
	}
	var out []types.Object
	for _, name := range p.Scope().Names() {
		if strings.HasPrefix(name, "Register") && strings.HasSuffix(name, "Handler") {
			out = append(out, p.Scope().Lookup(name))
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the generated package %s has no function that registers a handler", p.Path())
	}
	return out, nil
}

// resolveField resolves a field of a message to the Go field and its getter.
// A field in a oneof is a field of its wrapper type.
func resolveField(a *analysis, it lists.Item) ([]types.Object, error) {
	msg, field, ok := cutLast(it.Name)
	if !ok {
		return nil, fmt.Errorf("the field %q has no message", it.Name)
	}
	fields, err := a.messageFields(msg)
	if err != nil {
		return nil, err
	}
	objs, ok := fields[field]
	if !ok {
		return nil, fmt.Errorf("the Go type of the message %s has no field with the Protobuf name %s", msg, field)
	}
	return objs, nil
}

// messageFields returns the Protobuf fields of a message, with the Go field
// and the getter of each.
func (a *analysis) messageFields(msg string) (map[string][]types.Object, error) {
	path := a.impl.Module + protoDir
	p, err := a.pkg(path)
	if err != nil {
		return nil, err
	}
	obj := p.Scope().Lookup(strings.ReplaceAll(msg, ".", "_"))
	if obj == nil {
		return nil, fmt.Errorf("the package %s has no Go type for the message %s", path, msg)
	}
	st, ok := obj.Type().Underlying().(*types.Struct)
	if !ok {
		return nil, fmt.Errorf("the Go type of the message %s is not a struct", msg)
	}
	ptr := types.NewPointer(obj.Type())
	out := map[string][]types.Object{}
	add := func(owner *types.Struct, i int, goName string) {
		name, ok := protoName(owner.Tag(i))
		if !ok {
			return
		}
		objs := []types.Object{owner.Field(i)}
		if g, _, _ := types.LookupFieldOrMethod(ptr, true, p, "Get"+goName); g != nil {
			objs = append(objs, g)
		}
		out[name] = objs
	}
	for i := range st.NumFields() {
		f := st.Field(i)
		if _, ok := reflect.StructTag(st.Tag(i)).Lookup("protobuf_oneof"); ok {
			for _, w := range oneofWrappers(p, f.Type()) {
				add(w, 0, w.Field(0).Name())
			}
			continue
		}
		add(st, i, f.Name())
	}
	return out, nil
}

// oneofWrappers returns the structs of the package that implement the
// interface of a oneof, each with one field.
func oneofWrappers(p *types.Package, oneof types.Type) []*types.Struct {
	iface, ok := oneof.Underlying().(*types.Interface)
	if !ok {
		return nil
	}
	var out []*types.Struct
	for _, name := range p.Scope().Names() {
		tn, ok := p.Scope().Lookup(name).(*types.TypeName)
		if !ok {
			continue
		}
		st, ok := tn.Type().Underlying().(*types.Struct)
		if !ok || st.NumFields() != 1 || !types.Implements(types.NewPointer(tn.Type()), iface) {
			continue
		}
		out = append(out, st)
	}
	return out
}

// protoName returns the Protobuf name in the tag of a generated Go field.
func protoName(tag string) (string, bool) {
	v, ok := reflect.StructTag(tag).Lookup("protobuf")
	if !ok {
		return "", false
	}
	for part := range strings.SplitSeq(v, ",") {
		if name, ok := strings.CutPrefix(part, "name="); ok {
			return name, true
		}
	}
	return "", false
}

// resolveEnumValue resolves an enum value to the Go constant of its enum
// with its number.
func resolveEnumValue(a *analysis, it lists.Item) ([]types.Object, error) {
	enum, _, ok := cutLast(it.Name)
	if !ok {
		return nil, fmt.Errorf("the enum value %q has no enum", it.Name)
	}
	number := ""
	for _, at := range it.Attrs {
		if at.Key == "number" {
			number = at.Value
		}
	}
	path := a.impl.Module + protoDir
	p, err := a.pkg(path)
	if err != nil {
		return nil, err
	}
	tn, ok := p.Scope().Lookup(strings.ReplaceAll(enum, ".", "_")).(*types.TypeName)
	if !ok {
		return nil, fmt.Errorf("the package %s has no Go type for the enum %s", path, enum)
	}
	for _, name := range p.Scope().Names() {
		c, ok := p.Scope().Lookup(name).(*types.Const)
		if ok && types.Identical(c.Type(), tn.Type()) && c.Val().ExactString() == number {
			return []types.Object{c}, nil
		}
	}
	return nil, fmt.Errorf("the Go type of the enum %s has no constant with the number %q", enum, number)
}

func cutLast(s string) (string, string, bool) {
	i := strings.LastIndex(s, ".")
	if i < 0 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

// reverseFields finds the fields of the messages that the RPCs of the list
// return, and that the list does not have.
func (a *analysis) reverseFields(items []lists.Item) {
	listed := map[string]bool{}
	var queue []string
	for _, it := range items {
		switch it.Kind {
		case "field":
			listed[it.Name] = true
		case "rpc":
			for _, at := range it.Attrs {
				if at.Key == "response" {
					queue = append(queue, strings.TrimPrefix(at.Value, "stream "))
				}
			}
		}
	}
	p, err := a.pkg(a.impl.Module + protoDir)
	if err != nil {
		a.impl.Reverse = append(a.impl.Reverse, "cannot read the fields that the RPCs return: "+err.Error())
		return
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		msg := queue[0]
		queue = queue[1:]
		if seen[msg] {
			continue
		}
		seen[msg] = true
		fields, err := a.messageFields(msg)
		if err != nil {
			a.impl.Reverse = append(a.impl.Reverse, "cannot read the fields that the RPCs return: "+err.Error())
			continue
		}
		names := make([]string, 0, len(fields))
		for name := range fields {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			obj := fields[name][0]
			if !listed[msg+"."+name] {
				a.reverse(obj.Pos(), "the message %s, which an RPC of the list returns, has the field %s, and the list does not have it", msg, name)
			}
			if m, ok := messageOf(p, obj.Type()); ok {
				queue = append(queue, m)
			}
		}
	}
}

// messageOf returns the name of the message of the package that a field
// type holds: the type itself, the element of a list, or the value of a map.
func messageOf(p *types.Package, t types.Type) (string, bool) {
	for {
		switch u := t.(type) {
		case *types.Pointer:
			t = u.Elem()
			continue
		case *types.Slice:
			t = u.Elem()
			continue
		case *types.Map:
			t = u.Elem()
			continue
		}
		break
	}
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() != p {
		return "", false
	}
	if _, ok := n.Underlying().(*types.Struct); !ok {
		return "", false
	}
	return strings.ReplaceAll(n.Obj().Name(), "_", "."), true
}

// goName returns the Go identifier that the generator of the lists gives to
// a name: each part between "_", "-", and "." becomes one word with an
// uppercase first letter and lowercase letters after it.
func goName(name string) string {
	var b strings.Builder
	for part := range strings.FieldsFuncSeq(name, func(r rune) bool { return r == '_' || r == '-' || r == '.' }) {
		lower := strings.ToLower(part)
		b.WriteString(strings.ToUpper(lower[:1]) + lower[1:])
	}
	return b.String()
}

// camelName is goName for a name in camel case: it keeps the case of each
// letter after the first letter of each part.
func camelName(name string) string {
	var b strings.Builder
	for part := range strings.FieldsFuncSeq(name, func(r rune) bool { return r == '_' || r == '-' || r == '.' }) {
		b.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}
	return b.String()
}
