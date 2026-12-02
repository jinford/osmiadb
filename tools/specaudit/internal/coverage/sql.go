package coverage

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/types"
	"strings"

	"github.com/osmiadb/osmia/tools/specaudit/internal/lists"
)

// syntaxDir is the package of the SQL parser, relative to the module path of
// the root.
const syntaxDir = "/internal/queryprocessor/sql/syntax"

// The variables of the parser that name the statements and the types.
const (
	// statementTable is an array whose element for each constant of a
	// statement kind has the name of the statement as its first field.
	statementTable = "kinds"
	// typeTable is a map from the name of each type in upper case to the
	// constant of its kind.
	typeTable = "typeNames"
)

// operatorIdents maps each operator of the list to the identifiers of the
// parser that stand for it: a constant of an operator, or the type of the
// node that an operator without a constant makes. The keys are the names in
// the list.
var operatorIdents = map[string][]string{
	"arr[i]":                 {"OpIndex"},
	"->":                     {"OpJSON"},
	"->>":                    {"OpJSONText"},
	"単項 -":                   {"OpNeg"},
	"*":                      {"OpMul"},
	"/":                      {"OpDiv"},
	"%":                      {"OpMod"},
	"+":                      {"OpAdd"},
	"-":                      {"OpSub"},
	"||":                     {"OpConcat"},
	"[NOT] BETWEEN":          {"Between"},
	"[NOT] IN":               {"In"},
	"[NOT] LIKE":             {"Like"},
	"=":                      {"OpEq"},
	"!=":                     {"OpNe"},
	"<":                      {"OpLt"},
	"<=":                     {"OpLe"},
	">":                      {"OpGt"},
	">=":                     {"OpGe"},
	"IS [NOT] NULL":          {"IsNull"},
	"IS [NOT] DISTINCT FROM": {"OpDistinct", "OpNotDistinct"},
	"NOT":                    {"OpNot"},
	"AND":                    {"OpAnd"},
	"OR":                     {"OpOr"},
}

// syntaxTables holds what the check reads from the parser.
type syntaxTables struct {
	// statements maps the name of each statement to the constant of its
	// kind.
	statements map[string]types.Object
	// nodes maps the constant of a statement kind to the types of the nodes
	// whose Kind method can return it.
	nodes map[types.Object][]types.Object
	// types maps the name of each type in upper case to the constant of its
	// kind.
	types map[string]types.Object
}

// syntax reads the tables of the parser once.
func (a *analysis) syntax() (*syntaxTables, error) {
	if a.syntaxTables == nil && a.syntaxErr == nil {
		a.syntaxTables, a.syntaxErr = a.readSyntax()
	}
	return a.syntaxTables, a.syntaxErr
}

func (a *analysis) readSyntax() (*syntaxTables, error) {
	path := a.impl.Module + syntaxDir
	p, ok := a.byPath[path]
	if !ok || p.Types == nil {
		return nil, fmt.Errorf("the package %s does not exist", path)
	}
	t := &syntaxTables{
		statements: map[string]types.Object{},
		nodes:      map[types.Object][]types.Object{},
		types:      map[string]types.Object{},
	}
	var kindsLit, typesLit *ast.CompositeLit
	for _, f := range p.Syntax {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				for _, s := range d.Specs {
					vs, ok := s.(*ast.ValueSpec)
					if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
						continue
					}
					lit, _ := vs.Values[0].(*ast.CompositeLit)
					switch vs.Names[0].Name {
					case statementTable:
						kindsLit = lit
					case typeTable:
						typesLit = lit
					}
				}
			case *ast.FuncDecl:
				a.statementNode(p.TypesInfo, d, t)
			}
		}
	}
	if kindsLit == nil {
		return nil, fmt.Errorf("the package %s has no variable %s with a composite literal", path, statementTable)
	}
	if typesLit == nil {
		return nil, fmt.Errorf("the package %s has no variable %s with a composite literal", path, typeTable)
	}
	for _, e := range kindsLit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		v, ok := kv.Value.(*ast.CompositeLit)
		if !ok || len(v.Elts) == 0 {
			continue
		}
		name, ok := stringConstant(p.TypesInfo, v.Elts[0])
		if obj := objectOf(p.TypesInfo, kv.Key); ok && obj != nil {
			t.statements[name] = obj
		}
	}
	for _, e := range typesLit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		name, ok := stringConstant(p.TypesInfo, kv.Key)
		if obj := objectOf(p.TypesInfo, kv.Value); ok && obj != nil {
			t.types[name] = obj
		}
	}
	// A node type can return a kind only when the table has the kind.
	for c := range t.nodes {
		if !containsValue(t.statements, c) {
			delete(t.nodes, c)
		}
	}
	return t, nil
}

// statementNode adds the type of the receiver of a Kind method to each
// constant that the body of the method uses.
func (a *analysis) statementNode(info *types.Info, fd *ast.FuncDecl, t *syntaxTables) {
	if fd.Recv == nil || fd.Name.Name != "Kind" || fd.Body == nil {
		return
	}
	fn, ok := info.Defs[fd.Name].(*types.Func)
	if !ok {
		return
	}
	recv := fn.Type().(*types.Signature).Recv().Type()
	if ptr, ok := recv.(*types.Pointer); ok {
		recv = ptr.Elem()
	}
	named, ok := recv.(*types.Named)
	if !ok {
		return
	}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			if c, ok := info.Uses[id].(*types.Const); ok {
				t.nodes[c] = append(t.nodes[c], named.Obj())
			}
		}
		return true
	})
}

func containsValue(m map[string]types.Object, obj types.Object) bool {
	for _, o := range m {
		if o == obj {
			return true
		}
	}
	return false
}

// objectOf returns the object that an identifier, or the selector of a
// qualified identifier, refers to.
func objectOf(info *types.Info, e ast.Expr) types.Object {
	switch e := e.(type) {
	case *ast.Ident:
		return info.Uses[e]
	case *ast.SelectorExpr:
		return info.Uses[e.Sel]
	}
	return nil
}

func stringConstant(info *types.Info, e ast.Expr) (string, bool) {
	v := info.Types[e].Value
	if v == nil || v.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(v), true
}

// resolveStatement resolves a statement to the constant of its kind in the
// parser, and to the types of the nodes whose Kind method can return it.
func resolveStatement(a *analysis, it lists.Item) ([]types.Object, error) {
	t, err := a.syntax()
	if err != nil {
		return nil, err
	}
	c, ok := t.statements[it.Name]
	if !ok {
		return nil, fmt.Errorf("the variable %s of the package %s has no statement with the name %q", statementTable, a.impl.Module+syntaxDir, it.Name)
	}
	return append([]types.Object{c}, t.nodes[c]...), nil
}

// resolveType resolves a type to the constant of its kind in the parser. The
// name of the type is the part before "(" in upper case, so "DECIMAL(p, s)"
// is DECIMAL and "Array(T)" is ARRAY.
func resolveType(a *analysis, it lists.Item) ([]types.Object, error) {
	t, err := a.syntax()
	if err != nil {
		return nil, err
	}
	name, _, _ := strings.Cut(it.Name, "(")
	name = strings.ToUpper(strings.TrimSpace(name))
	c, ok := t.types[name]
	if !ok {
		return nil, fmt.Errorf("the variable %s of the package %s has no type with the name %q", typeTable, a.impl.Module+syntaxDir, name)
	}
	return []types.Object{c}, nil
}

// resolveOperator resolves an operator to the identifiers of the parser that
// operatorIdents gives.
func resolveOperator(a *analysis, it lists.Item) ([]types.Object, error) {
	idents, ok := operatorIdents[it.Name]
	if !ok {
		return nil, fmt.Errorf("the check has no identifier of the parser for the operator %q", it.Name)
	}
	var out []types.Object
	for _, id := range idents {
		obj, err := a.lookup(a.impl.Module+syntaxDir, id)
		if err != nil {
			return nil, err
		}
		out = append(out, obj)
	}
	return out, nil
}

// resolveMetadataValue resolves a value of a field of the metadata, named
// "<field>=<value>", to the generated identifier of the field. The value has
// no identifier, so the item has no objects: the code uses the item when
// one call gets both the field and the value as a constant.
func resolveMetadataValue(a *analysis, it lists.Item) ([]types.Object, error) {
	field, value, ok := strings.Cut(it.Name, "=")
	if !ok || field == "" || value == "" {
		return nil, fmt.Errorf("the metadata value %q is not <field>=<value>", it.Name)
	}
	obj, err := a.lookup(a.impl.Module+genDefsDir+"reasons", "Metadata"+camelName(field))
	if err != nil {
		return nil, err
	}
	a.valueFields[Key{it.Kind, it.Name}] = obj
	return nil, nil
}

// recordConstantArgs records, for each object that an argument of a call
// names, each string constant that another argument of the call has.
func (a *analysis) recordConstantArgs(info *types.Info, call *ast.CallExpr) {
	var objs []types.Object
	var values []string
	for _, arg := range call.Args {
		if obj := objectOf(info, arg); obj != nil {
			objs = append(objs, obj)
		}
		if v, ok := stringConstant(info, arg); ok {
			values = append(values, v)
		}
	}
	for _, obj := range objs {
		for _, v := range values {
			if a.constantArgs[obj] == nil {
				a.constantArgs[obj] = map[string]bool{}
			}
			a.constantArgs[obj][v] = true
		}
	}
}

// metadataValueUsed tells whether one call of the code gets both the field
// and the value of a metadata value.
func (a *analysis) metadataValueUsed(k Key) bool {
	_, value, _ := strings.Cut(k.Name, "=")
	field, ok := a.valueFields[k]
	return ok && a.constantArgs[field][value]
}
