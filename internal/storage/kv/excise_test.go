package kv_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// pebblePath starts the import path of each package of Pebble.
const pebblePath = "github.com/cockroachdb/pebble"

// exciseMethods are the methods of Pebble that change what a snapshot taken
// before them reads: the excise of a range, and the ingest that excises. They
// remove the keys of the range from the older snapshots too, so a read in
// progress would lose its rows.
var exciseMethods = []string{"Excise", "IngestAndExcise"}

// TestTheStoreUsesNoExcise reads the Go source of the module, without its
// tests. No file that imports Pebble names a method of exciseMethods.
func TestTheStoreUsesNoExcise(t *testing.T) {
	root := moduleRoot(t)
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		uses, imports, err := exciseUses(path, src)
		if err != nil {
			return err
		}
		if imports {
			files++
		}
		for _, u := range uses {
			t.Errorf("%s: the storage uses %s of Pebble, which changes what an older snapshot reads", u.pos, u.method)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Fatalf("no file under %s imports Pebble, so the test reads no source of the storage", root)
	}
}

// TestExciseUsesFindsEachUseOfExcise checks the check of
// TestTheStoreUsesNoExcise on a source that calls each method of
// exciseMethods, and takes one as a value.
func TestExciseUsesFindsEachUseOfExcise(t *testing.T) {
	const src = `package p

import pebble "github.com/cockroachdb/pebble/v2"

func f(db *pebble.DB, r pebble.KeyRange) {
	_ = db.Excise(nil, r)
	_, _ = db.IngestAndExcise(nil, nil, nil, nil, r)
	g := db.Excise
	_ = db.DeleteRange(r.Start, r.End, pebble.NoSync)
	_ = g
}
`
	uses, imports, err := exciseUses("p.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, u := range uses {
		got = append(got, u.pos+" "+u.method)
	}
	want := []string{"p.go:6:9 Excise", "p.go:7:12 IngestAndExcise", "p.go:8:10 Excise"}
	if !imports || !slices.Equal(got, want) {
		t.Errorf("exciseUses = %q, imports %v; want %q, imports true", got, imports, want)
	}
	if uses, imports, err := exciseUses("q.go", []byte("package q\n\nfunc f(db interface{ Excise() }) { db.Excise() }\n")); err != nil || imports || len(uses) != 0 {
		t.Errorf("exciseUses of a file that does not import Pebble = %v, imports %v, %v; want no use", uses, imports, err)
	}
}

// exciseUse is a use of a method of exciseMethods at a position.
type exciseUse struct {
	pos, method string
}

// exciseUses parses the Go source src of the file name. It returns each use
// of a method of exciseMethods, when the file imports Pebble, and whether it
// imports Pebble.
func exciseUses(name string, src []byte) (uses []exciseUse, imports bool, err error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, false, err
	}
	for _, spec := range f.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, false, err
		}
		if path == pebblePath || strings.HasPrefix(path, pebblePath+"/") {
			imports = true
		}
	}
	if !imports {
		return nil, false, nil
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && slices.Contains(exciseMethods, sel.Sel.Name) {
			uses = append(uses, exciseUse{pos: fset.Position(sel.Sel.Pos()).String(), method: sel.Sel.Name})
		}
		return true
	})
	return uses, true, nil
}

// moduleRoot returns the directory of the go.mod of the module that holds
// the working directory of the test.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the working directory of the test")
		}
		dir = parent
	}
}
