//go:build osmiatest

package testport

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/testports"
)

// repoDir is the root of the repository, from the directory of the tests.
var repoDir = filepath.Join("..", "..", "..")

// TestEachNameIsUsedByATest checks that the test code uses each name of the
// list of names: that the name appears in quotes in a file of the test code.
// A name that no test uses checks nothing, so it does not stay in the list.
// The test code is the files *_test.go and the Go files under test/. The
// tests of this package and the generated list are not counted, because
// they name every name without a test of what it does.
func TestEachNameIsUsedByATest(t *testing.T) {
	var code strings.Builder
	err := filepath.WalkDir(repoDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repoDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch rel {
			case ".git", "internal/testkit/testport", "internal/gen":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || !strings.HasSuffix(rel, "_test.go") && !strings.HasPrefix(rel, "test/") {
			return nil
		}
		b, err := os.ReadFile(p)
		code.Write(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	all := code.String()
	if !strings.Contains(all, `"serve_twice"`) {
		t.Fatal("the test code does not have the name serve_twice, which a conformance test uses; the walk of the test code is wrong")
	}
	for _, item := range testports.All() {
		if !strings.Contains(all, `"`+item.Name()+`"`) {
			t.Errorf("no test uses the %s %q; add a test that uses it, or move it to the retired names of the list", item.Port(), item.Name())
		}
	}
}
