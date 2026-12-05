package kv_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// decoderName matches the name of a function that decodes bytes: Decode,
// Parse, and Unseal, with a capital or a small first letter, and the rest of
// the name.
var decoderName = regexp.MustCompile(`^([Dd]ecode|[Pp]arse|[Uu]nseal)`)

// unfuzzed returns the decoders of the package in dir that no fuzz target of
// the package reaches: a function whose name decoderName matches, which no
// fuzz target calls, and which no such function that a fuzz target reaches
// calls. The functions are those of the files of dir that do not end in
// _test.go, and the fuzz targets are the functions Fuzz* of the files that
// do.
func unfuzzed(dir string) ([]string, error) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	// calls holds the names that the body of each decoder calls, and fuzzed
	// the names that the fuzz targets call.
	calls := map[string][]string{}
	fuzzed := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, err
		}
		test := strings.HasSuffix(name, "_test.go")
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Recv != nil {
				continue
			}
			switch {
			case test && strings.HasPrefix(fn.Name.Name, "Fuzz"):
				for _, c := range called(fn.Body) {
					fuzzed[c] = true
				}
			case !test && decoderName.MatchString(fn.Name.Name):
				calls[fn.Name.Name] = called(fn.Body)
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for d, cs := range calls {
			if !fuzzed[d] {
				continue
			}
			for _, c := range cs {
				if _, ok := calls[c]; ok && !fuzzed[c] {
					fuzzed[c], changed = true, true
				}
			}
		}
	}
	var out []string
	for d := range calls {
		if !fuzzed[d] {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return out, nil
}

// called returns the names of the functions that body calls, by their
// names, also through a package name or a closure.
func called(body *ast.BlockStmt) []string {
	var out []string
	ast.Inspect(body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch f := c.Fun.(type) {
		case *ast.Ident:
			out = append(out, f.Name)
		case *ast.SelectorExpr:
			out = append(out, f.Sel.Name)
		}
		return true
	})
	return out
}

// TestEachDecoderOfTheDiskHasAFuzzTarget checks that each function of the
// packages of the storage engine that decodes bytes, which come from the
// disk, is reached by a fuzz target of its package: the target calls it,
// or calls a decoder that calls it.
func TestEachDecoderOfTheDiskHasAFuzzTarget(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join("internal", "*"))
	if err != nil {
		t.Fatal(err)
	}
	shared, err := filepath.Glob(filepath.Join("..", "internal", "*"))
	if err != nil {
		t.Fatal(err)
	}
	dirs = append(dirs, shared...)
	decoders := 0
	for _, dir := range dirs {
		got, err := unfuzzed(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) > 0 {
			t.Errorf("the decoders %q of %s have no fuzz target", got, dir)
		}
	}
	for _, dir := range dirs {
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			b, err := os.ReadFile(n)
			if err != nil {
				t.Fatal(err)
			}
			decoders += len(regexp.MustCompile(`(?m)^func (Decode|decode|Parse|Unseal)`).FindAll(b, -1))
		}
	}
	if decoders < 10 {
		t.Errorf("the packages of the storage engine have %d decoders, want the decoders of the formats of the disk", decoders)
	}
}

// TestTheCheckOfTheDecodersFindsADecoderWithNoFuzzTarget gives the check a
// package with two decoders and a fuzz target that reaches one of them. The
// check reports the other one.
func TestTheCheckOfTheDecodersFindsADecoderWithNoFuzzTarget(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"a.go":      "package a\n\nfunc DecodeA(b []byte) int { return decodeInner(b) }\n\nfunc decodeInner(b []byte) int { return len(b) }\n\nfunc ParseB(s string) int { return len(s) }\n",
		"a_test.go": "package a\n\nimport \"testing\"\n\nfunc FuzzDecodeA(f *testing.F) { f.Fuzz(func(t *testing.T, b []byte) { DecodeA(b) }) }\n",
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := unfuzzed(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ParseB"}; !slices.Equal(got, want) {
		t.Errorf("unfuzzed = %q, want %q", got, want)
	}
}
