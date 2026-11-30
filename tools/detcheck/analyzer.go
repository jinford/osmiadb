package main

import (
	"go/ast"
	"go/types"
	"slices"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

// Analyzer reports the code whose result changes from run to run.
var Analyzer = &analysis.Analyzer{
	Name:     "detcheck",
	Doc:      "report goroutines, select, and the order of maps, which change from run to run",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

// mapIterators are the functions of the package maps that give the entries
// of a map in the order of the map.
var mapIterators = []string{"Keys", "Values", "All"}

// sorters are the functions of the package slices that sort what an
// iterator gives, so that the order of the map does not matter.
var sorters = []string{"Sorted", "SortedFunc", "SortedStableFunc"}

func run(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	// sorted holds the identifiers of the map iterators that are the
	// argument of a sorter. The inspector visits a call before its
	// arguments, so a sorter marks its argument before the identifier is
	// visited.
	sorted := map[*ast.Ident]bool{}
	filter := []ast.Node{(*ast.GoStmt)(nil), (*ast.SelectStmt)(nil), (*ast.RangeStmt)(nil), (*ast.CallExpr)(nil), (*ast.Ident)(nil)}
	insp.Preorder(filter, func(n ast.Node) {
		switch n := n.(type) {
		case *ast.GoStmt:
			pass.Reportf(n.Pos(), "the state machine starts no goroutine, because the order in which goroutines run changes from run to run")
		case *ast.SelectStmt:
			pass.Reportf(n.Pos(), "the state machine has no select, because select picks among the ready cases at random")
		case *ast.RangeStmt:
			if t := pass.TypesInfo.TypeOf(n.X); t != nil && isMap(t) {
				pass.Reportf(n.X.Pos(), "the state machine ranges over no map, because the order of a map changes from run to run; range over the sorted keys, as in slices.Sorted(maps.Keys(m))")
			}
		case *ast.CallExpr:
			if isFunc(pass, funcIdent(n.Fun), "slices", sorters) && len(n.Args) > 0 {
				if arg, ok := ast.Unparen(n.Args[0]).(*ast.CallExpr); ok {
					if id := funcIdent(arg.Fun); isFunc(pass, id, "maps", mapIterators) {
						sorted[id] = true
					}
				}
			}
		case *ast.Ident:
			if isFunc(pass, n, "maps", mapIterators) && !sorted[n] {
				pass.Reportf(n.Pos(), "the state machine uses maps.%s only as the argument of slices.Sorted, slices.SortedFunc, or slices.SortedStableFunc, because the order of a map changes from run to run", n.Name)
			}
		}
	})
	return nil, nil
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

// isMap reports whether ranging over a value of type t ranges over a map: t
// is a map, or a type parameter whose constraint has a map in its terms.
func isMap(t types.Type) bool {
	if tp, ok := types.Unalias(t).(*types.TypeParam); ok {
		return hasMapTerm(tp.Constraint())
	}
	_, ok := t.Underlying().(*types.Map)
	return ok
}

// hasMapTerm reports whether the type t of a constraint, or of one of its
// terms, is a map.
func hasMapTerm(t types.Type) bool {
	switch u := t.Underlying().(type) {
	case *types.Map:
		return true
	case *types.Union:
		for i := range u.Len() {
			if hasMapTerm(u.Term(i).Type()) {
				return true
			}
		}
	case *types.Interface:
		for i := range u.NumEmbeddeds() {
			if hasMapTerm(u.EmbeddedType(i)) {
				return true
			}
		}
	}
	return false
}
