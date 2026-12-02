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

// Analyzer reports the code with which test code runs something beside a
// test, or waits for it, by hand.
var Analyzer = &analysis.Analyzer{
	Name:     "testcheck",
	Doc:      "report goroutines, select between channels, and time limits in test code",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

// directive begins the comment that allows one place.
const directive = "//testcheck:allow"

// limits are the functions of the package context that give a context a
// time limit.
var limits = []string{"WithTimeout", "WithTimeoutCause", "WithDeadline", "WithDeadlineCause"}

// bubbles are the functions of the package testing/synctest that run a
// function in a bubble.
var bubbles = []string{"Test"}

// noGoroutine is the message for a place that starts a goroutine.
const noGoroutine = "test code starts no goroutine outside a bubble of testing/synctest, because a wait that a test writes for a goroutine can decide from an old state"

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

// helper is the function that runs the tests of a test binary, and checks
// the goroutines that remain after them.
const helper = "github.com/osmiadb/osmia/internal/testkit/leakcheck.Run"

// module is the module whose test binaries run their tests through the
// helper. The other modules of the repository cannot import its internal
// packages without a dependency on the server.
const module = "github.com/osmiadb/osmia"

func run(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	if pass.Pkg.Name() == "main" && strings.HasSuffix(pass.Pkg.Path(), ".test") {
		checkTestMain(pass)
		return nil, nil
	}
	// The packages under test/ hold only test code.
	suite := slices.Contains(strings.Split(pass.Pkg.Path(), "/"), "test")
	allowed, err := allowances(pass)
	if err != nil {
		return nil, err
	}

	// report reports the node n of test code with the message msg, unless a
	// comment allows it.
	report := func(n ast.Node, msg string) {
		p := position(pass, n.Pos())
		if !suite && !strings.HasSuffix(p.Filename, "_test.go") {
			return
		}
		if a := allowed[place{p.Filename, p.Line}]; a != nil && !a.alone {
			a.used = true
			return
		}
		if a := allowed[place{p.Filename, p.Line - 1}]; a != nil && a.alone {
			a.used = true
			return
		}
		pass.Reportf(n.Pos(), "%s; when this place needs it, write %s and the reason on the line above", msg, directive)
	}

	filter := []ast.Node{(*ast.GoStmt)(nil), (*ast.SelectStmt)(nil), (*ast.Ident)(nil)}
	insp.WithStack(filter, func(n ast.Node, push bool, stack []ast.Node) bool {
		if !push {
			return true
		}
		switch n := n.(type) {
		case *ast.GoStmt:
			if !inBubble(pass, stack) {
				report(n, noGoroutine)
			}
		case *ast.SelectStmt:
			channels := 0
			for _, c := range n.Body.List {
				if c.(*ast.CommClause).Comm != nil {
					channels++
				}
			}
			if channels >= 2 {
				report(n, "test code has no select with two or more channel cases, because select picks among the ready cases at random")
			}
		case *ast.Ident:
			var msg string
			switch {
			case isFunc(pass, n, "context", limits):
				msg = "test code gives no context a time limit outside a bubble of testing/synctest, because a test does not wait on real time"
			case isMethod(pass, n, "sync", "WaitGroup", "Go"):
				// The method starts a goroutine, as a go statement does.
				msg = noGoroutine
			case isMethod(pass, n, "testing", "M", "Run"):
				report(n, "test code runs the tests through "+helper+", because it checks that no goroutine remains after them")
			}
			if msg != "" && !inBubble(pass, stack) {
				report(n, msg)
			}
		}
		return true
	})

	for _, a := range allowed {
		if !a.used {
			pass.Reportf(a.pos, "%s allows nothing here: no goroutine, select, or time limit of test code begins on this line or on the next line", directive)
		}
	}
	return nil, nil
}

// checkTestMain checks the generated main package of a test binary. It
// reports a test binary without TestMain, because only TestMain can run the
// tests through the helper. It reports at the first test of the binary.
func checkTestMain(pass *analysis.Pass) {
	if pass.Module != nil && pass.Module.Path != "" && pass.Module.Path != module {
		return
	}
	at := token.NoPos
	for _, f := range pass.Files {
		for id, obj := range pass.TypesInfo.Uses {
			fn, ok := obj.(*types.Func)
			if !ok || fn.Pkg() == nil || fn.Pkg() == pass.Pkg || id.Pos() < f.Pos() || id.Pos() > f.End() {
				continue
			}
			if fn.Name() == "TestMain" {
				return
			}
			if strings.HasSuffix(pass.Fset.Position(fn.Pos()).Filename, "_test.go") && (at == token.NoPos || fn.Pos() < at) {
				at = fn.Pos()
			}
		}
	}
	if at == token.NoPos && len(pass.Files) > 0 {
		at = pass.Files[0].Package
	}
	pass.Reportf(at, "the tests of %s have no TestMain; write func TestMain(m *testing.M) { os.Exit(leakcheck.Run(m)) }, because %s checks that no goroutine remains after the tests", strings.TrimSuffix(pass.Pkg.Path(), ".test"), helper)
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

// inBubble reports whether the node at the top of the stack is in a function
// literal that is an argument of a function that runs it in a bubble.
func inBubble(pass *analysis.Pass, stack []ast.Node) bool {
	for i := 1; i < len(stack); i++ {
		lit, ok := stack[i].(*ast.FuncLit)
		if !ok {
			continue
		}
		call, ok := stack[i-1].(*ast.CallExpr)
		if ok && isFunc(pass, funcIdent(call.Fun), "testing/synctest", bubbles) && slices.Contains(call.Args, ast.Expr(lit)) {
			return true
		}
	}
	return false
}

// funcIdent returns the identifier that names the function of a call: f in
// f(x), pkg.f(x), and pkg.f[T](x). It returns nil for any other expression.
func funcIdent(fun ast.Expr) *ast.Ident {
	switch f := ast.Unparen(fun).(type) {
	case *ast.Ident:
		return f
	case *ast.SelectorExpr:
		return f.Sel
	case *ast.IndexExpr:
		return funcIdent(f.X)
	case *ast.IndexListExpr:
		return funcIdent(f.X)
	}
	return nil
}

// isFunc reports whether id refers to one of the functions names of the
// standard package with the path pkg.
func isFunc(pass *analysis.Pass, id *ast.Ident, pkg string, names []string) bool {
	if id == nil {
		return false
	}
	fn, ok := pass.TypesInfo.Uses[id].(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == pkg && slices.Contains(names, fn.Name())
}

// isMethod reports whether id refers to the method name of the type recv of
// the standard package with the path pkg, or of a pointer to that type.
func isMethod(pass *analysis.Pass, id *ast.Ident, pkg, recv, name string) bool {
	fn, ok := pass.TypesInfo.Uses[id].(*types.Func)
	if !ok || fn.Name() != name || fn.Signature().Recv() == nil {
		return false
	}
	t := fn.Signature().Recv().Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := t.(*types.Named)
	return ok && named.Obj().Name() == recv && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == pkg
}
