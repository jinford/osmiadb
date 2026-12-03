package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

// Analyzer reports the calls that build an error or a log line from a value
// that can hold data.
var Analyzer = &analysis.Analyzer{
	Name:     "msgcheck",
	Doc:      "report errors and log lines whose message is not a constant, or whose arguments can hold data",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

// The packages whose functions build errors and log lines.
const (
	dberrPkg   = "github.com/osmiadb/osmia/internal/dberr"
	loggingPkg = "github.com/osmiadb/osmia/internal/logging"
	eventsPkg  = "github.com/osmiadb/osmia/internal/gen/defs/events"
)

// dataValues are the types that hold a value of a row, a literal, or a
// parameter, by the path of their package. A method of such a type returns
// the data that the value holds, except the methods in dataValueMeta, which
// return its type or whether it is NULL.
var dataValues = map[string]string{
	"github.com/osmiadb/osmia/internal/queryprocessor/types": "Value",
	"github.com/osmiadb/osmia/api/go/osmia/v1":               "Value",
}

// dataValueMeta are the methods of the types of dataValues that do not
// return the data of the value.
var dataValueMeta = []string{"IsNull", "Kind", "GetKind"}

// directive begins the comment that allows one place.
const directive = "//msgcheck:allow"

// attrFuncs are the functions of log/slog that build an attribute from a key
// and a value.
var attrFuncs = []string{"Any", "Bool", "Duration", "Float64", "Int", "Int64", "String", "Time", "Uint64"}

// The messages of the findings.
const (
	notConstant = "the message of an error or a log line is a constant, or a call of fmt.Sprintf with a constant format, because a message built from a value can hold data"
	notAllowed  = "an argument of an error or a log line is a constant, or has an integer, a float, or a boolean type, because another value can hold data"
	notData     = "an argument of an error or a log line is not the data of a value of a row, a literal, or a parameter, even when it is an integer, a float, or a boolean"
	notAttr     = "an attribute of a log line is a call of a function of log/slog with a constant key, so that msgcheck can check its value"
)

// place is a line of a file.
type place struct {
	file string
	line int
}

// allowance is one comment that begins with the directive.
type allowance struct {
	pos token.Pos
	// alone says that the comment is the only text of its line. Such a
	// comment allows the line after it. A comment at the end of a line of
	// code allows that line.
	alone bool
	// used says that the comment allowed a place.
	used bool
}

func run(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	allowed, err := allowances(pass)
	if err != nil {
		return nil, err
	}

	// report reports the expression e with the message msg, unless a comment
	// allows it.
	report := func(e ast.Expr, msg string) {
		p := position(pass, e.Pos())
		if a := allowed[place{p.Filename, p.Line}]; a != nil && !a.alone {
			a.used = true
			return
		}
		if a := allowed[place{p.Filename, p.Line - 1}]; a != nil && a.alone {
			a.used = true
			return
		}
		pass.Reportf(e.Pos(), "%s; when the value is one that errors and logs may hold, such as the name of an object, write %s and the reason on the line above", msg, directive)
	}

	insp.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		if strings.HasSuffix(position(pass, call.Pos()).Filename, "_test.go") {
			return
		}
		fn := callee(pass, call)
		if fn == nil || fn.Pkg() == nil {
			return
		}
		switch {
		case isFunc(fn, dberrPkg, "New") && len(call.Args) >= 2:
			if r, ok := ast.Unparen(call.Args[0]).(*ast.CallExpr); ok {
				if m := callee(pass, r); m != nil && isMethod(m, dberrPkg, "Error", "Reason") {
					pass.Reportf(call.Pos(), "dberr.New with the reason of another *dberr.Error drops the metadata and the cause of that error; call Within on it to put text in front of its message")
				}
			}
			checkMessage(pass, call.Args[1], report)
		case isMethod(fn, dberrPkg, "Error", "Within") && len(call.Args) == 1:
			checkMessage(pass, call.Args[0], report)
		case isFunc(fn, dberrPkg, "Field") && len(call.Args) == 2:
			checkArg(pass, call.Args[1], report)
		case isMethod(fn, loggingPkg, "Logger", "Debug") && len(call.Args) >= 2:
			checkMessage(pass, call.Args[1], report)
			if call.Ellipsis.IsValid() {
				report(call.Args[len(call.Args)-1], notAttr)
				return
			}
			for _, a := range call.Args[2:] {
				checkAttr(pass, a, report)
			}
		case fn.Pkg().Path() == eventsPkg && fn.Signature().Recv() == nil && returnsRecord(fn):
			for _, a := range call.Args {
				checkArg(pass, a, report)
			}
		}
	})

	for _, a := range allowed {
		if !a.used {
			pass.Reportf(a.pos, "%s allows nothing here: no argument of an error or a log line on this line or on the next line needs it", directive)
		}
	}
	return nil, nil
}

// checkMessage reports the message e of an error or a log line when it is
// not a constant, or a call of fmt.Sprintf with a constant format and allowed
// arguments.
func checkMessage(pass *analysis.Pass, e ast.Expr, report func(ast.Expr, string)) {
	if isConstant(pass, e) {
		return
	}
	if call, ok := ast.Unparen(e).(*ast.CallExpr); ok {
		if fn := callee(pass, call); fn != nil && fn.Pkg() != nil && isFunc(fn, "fmt", "Sprintf") && len(call.Args) >= 1 && isConstant(pass, call.Args[0]) {
			if call.Ellipsis.IsValid() {
				report(call.Args[len(call.Args)-1], notAllowed)
				return
			}
			for _, a := range call.Args[1:] {
				checkArg(pass, a, report)
			}
			return
		}
	}
	report(e, notConstant)
}

// checkArg reports the argument e when it is not a constant, and its type is
// not an integer, a float, or a boolean type. It also reports e when it reads
// the data of a value of a row, a literal, or a parameter.
func checkArg(pass *analysis.Pass, e ast.Expr, report func(ast.Expr, string)) {
	if isConstant(pass, e) {
		return
	}
	if readsData(pass, e) {
		report(e, notData)
		return
	}
	if b, ok := pass.TypesInfo.TypeOf(e).Underlying().(*types.Basic); ok && b.Info()&(types.IsInteger|types.IsFloat|types.IsBoolean) != 0 {
		return
	}
	report(e, notAllowed)
}

// readsData reports whether e is a call of a method of a type of dataValues
// that returns the data of the value, or a conversion of such a call.
func readsData(pass *analysis.Pass, e ast.Expr) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return false
	}
	if tv, ok := pass.TypesInfo.Types[call.Fun]; ok && tv.IsType() && len(call.Args) == 1 {
		return readsData(pass, call.Args[0])
	}
	fn := callee(pass, call)
	if fn == nil || fn.Pkg() == nil || slices.Contains(dataValueMeta, fn.Name()) {
		return false
	}
	recv, ok := dataValues[fn.Pkg().Path()]
	return ok && isMethod(fn, fn.Pkg().Path(), recv, fn.Name())
}

// checkAttr reports the attribute e of a log line when it is not a call of a
// function of log/slog with a constant key, and checks the value.
func checkAttr(pass *analysis.Pass, e ast.Expr, report func(ast.Expr, string)) {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		report(e, notAttr)
		return
	}
	fn := callee(pass, call)
	if fn == nil || fn.Pkg() == nil || !slices.ContainsFunc(attrFuncs, func(name string) bool { return isFunc(fn, "log/slog", name) }) || len(call.Args) != 2 || !isConstant(pass, call.Args[0]) {
		report(e, notAttr)
		return
	}
	checkArg(pass, call.Args[1], report)
}

// isConstant reports whether e is a constant expression.
func isConstant(pass *analysis.Pass, e ast.Expr) bool {
	tv, ok := pass.TypesInfo.Types[e]
	return ok && (tv.Value != nil || tv.IsNil())
}

// callee returns the function or the method that call calls, or nil when it
// calls something else, such as a function value.
func callee(pass *analysis.Pass, call *ast.CallExpr) *types.Func {
	var id *ast.Ident
	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	default:
		return nil
	}
	fn, _ := pass.TypesInfo.Uses[id].(*types.Func)
	return fn
}

// isFunc reports whether fn is the function name of the package with the
// path pkg.
func isFunc(fn *types.Func, pkg, name string) bool {
	return fn.Pkg().Path() == pkg && fn.Name() == name && fn.Signature().Recv() == nil
}

// isMethod reports whether fn is the method name of the type recv of the
// package with the path pkg, or of a pointer to that type.
func isMethod(fn *types.Func, pkg, recv, name string) bool {
	r := fn.Signature().Recv()
	if r == nil || fn.Name() != name || fn.Pkg().Path() != pkg {
		return false
	}
	t := r.Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := t.(*types.Named)
	return ok && named.Obj().Name() == recv
}

// returnsRecord reports whether fn returns one Record of the package of the
// events.
func returnsRecord(fn *types.Func) bool {
	res := fn.Signature().Results()
	if res.Len() != 1 {
		return false
	}
	named, ok := res.At(0).Type().(*types.Named)
	return ok && named.Obj().Name() == "Record" && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == eventsPkg
}

// allowances returns the comments of the package that begin with the
// directive, by their place. It reports a comment that gives no reason.
func allowances(pass *analysis.Pass) (map[place]*allowance, error) {
	allowed := map[place]*allowance{}
	for _, f := range pass.Files {
		var src []byte
		for _, group := range f.Comments {
			for _, c := range group.List {
				reason, ok := strings.CutPrefix(c.Text, directive)
				if !ok || reason != "" && !strings.HasPrefix(reason, " ") {
					continue
				}
				if strings.TrimSpace(reason) == "" {
					pass.Reportf(c.Pos(), "%s needs the reason after it", directive)
				}
				tf := pass.Fset.File(c.Pos())
				p := position(pass, c.Pos())
				if src == nil {
					b, err := pass.ReadFile(p.Filename)
					if err != nil {
						return nil, err
					}
					src = b
				}
				before := src[tf.Offset(tf.LineStart(p.Line)):tf.Offset(c.Pos())]
				allowed[place{p.Filename, p.Line}] = &allowance{pos: c.Pos(), alone: strings.TrimSpace(string(before)) == ""}
			}
		}
	}
	return allowed, nil
}

// position returns the file and the line of pos as they are in the file. A
// line directive does not change them.
func position(pass *analysis.Pass, pos token.Pos) token.Position {
	return pass.Fset.PositionFor(pos, false)
}
