package kv_test

import (
	"bufio"
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// pebbleModule is the module path of Pebble. No Go module of the repository
// requires it, directly or through another module.
const pebbleModule = "github.com/cockroachdb/pebble"

// filesNaming returns the go.mod and go.sum files under root that name the
// module path module, or a module path that starts with it and "/", in the
// order of their paths. A Go module lists in its go.mod each module that
// its build needs, and in its go.sum the checksums of each of them, so a
// module that requires module has it in one of the two. It does not look in
// the directories testdata and .git, which hold no module of the
// repository.
func filesNaming(root, module string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (d.Name() == "testdata" || d.Name() == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "go.mod" && d.Name() != "go.sum" {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if names(b, module) {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the go.mod and go.sum files under %s: %w", root, err)
	}
	slices.Sort(out)
	return out, nil
}

// names reports whether a field of a line of the go.mod or go.sum file b is
// module, or starts with module and "/" or "@".
func names(b []byte, module string) bool {
	s := bufio.NewScanner(bytes.NewReader(b))
	for s.Scan() {
		for _, f := range strings.Fields(s.Text()) {
			if f == module || strings.HasPrefix(f, module+"/") || strings.HasPrefix(f, module+"@") {
				return true
			}
		}
	}
	return false
}

// TestNoGoModuleRequiresPebble checks that no Go module of the repository
// requires Pebble: no go.mod and no go.sum of the repository names it.
func TestNoGoModuleRequiresPebble(t *testing.T) {
	files, err := filesNaming(filepath.Join("..", "..", ".."), pebbleModule)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) > 0 {
		t.Errorf("the files %q name the module %s, want no Go module that requires it", files, pebbleModule)
	}
}

// TestFilesNamingFindsAModuleInAGoSum gives the check of the modules a tree
// whose go.sum names a module and a module under it. The check finds the
// go.sum, and leaves out a module whose path only starts with the same
// letters, and a file under testdata.
func TestFilesNamingFindsAModuleInAGoSum(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/a\n\nrequire example.com/b v1.0.0\n")
	write("go.sum", "example.com/b v1.0.0 h1:x=\nexample.com/db/v2 v2.0.0/go.mod h1:y=\n")
	write("sub/go.mod", "module example.com/sub\n\nrequire example.com/dbx v1.0.0\n")
	write("testdata/go.sum", "example.com/db v1.0.0 h1:z=\n")
	got, err := filesNaming(root, "example.com/db")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(root, "go.sum")}; !slices.Equal(got, want) {
		t.Errorf("filesNaming = %q, want %q", got, want)
	}
}
