// Package conformance holds the conformance tests of OsmiaDB. Each test
// checks one rule of the specification. It operates the osmia binary only
// through its public entry points, and observes only what they return.
//
// TestMain builds the osmia binary once for the test run. The tests start it
// with startOsmia, and run one scenario across combinations of entry point,
// configuration, and send mode with runScenario. The tests whose names start
// with TestRunner check these helpers, not a rule.
package conformance

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// osmiaPackage is the import path of the osmia command.
const osmiaPackage = "github.com/jinford/osmiadb/cmd/osmia"

// osmiaPath is the path of the osmia binary that TestMain builds.
var osmiaPath string

// childEnv names the environment variable that makes the test binary run as
// the child process of a self-test. Its value is the name of that self-test.
// A child does not build osmia.
const childEnv = "CONFORMANCE_CHILD"

func TestMain(m *testing.M) {
	if os.Getenv(childEnv) != "" {
		os.Exit(m.Run())
	}
	code, err := runWithOsmia(m)
	if err != nil {
		if _, werr := fmt.Fprintf(os.Stderr, "conformance: %v\n", err); werr != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
	os.Exit(code)
}

// runWithOsmia builds osmia into a temporary directory, runs the tests, and
// removes the directory.
func runWithOsmia(m *testing.M) (code int, err error) {
	dir, err := os.MkdirTemp("", "osmia-conformance-")
	if err != nil {
		return 0, fmt.Errorf("create a directory for the osmia binary: %w", err)
	}
	defer func() {
		if rerr := os.RemoveAll(dir); rerr != nil {
			err = errors.Join(err, fmt.Errorf("remove the directory of the osmia binary: %w", rerr))
		}
	}()
	osmiaPath = filepath.Join(dir, "osmia")
	if err := build(osmiaPackage, osmiaPath); err != nil {
		return 0, err
	}
	return m.Run(), nil
}

// build builds the Go package pkg into the file out, without cgo, as the
// release build does.
func build(pkg, out string) error {
	cmd := exec.Command("go", "build", "-trimpath", "-o", out, pkg)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build %s: %w\n%s", pkg, err, output)
	}
	return nil
}

// runsAsChild reports whether the test binary runs as the child process of
// the self-test t.
func runsAsChild(t *testing.T) bool {
	return os.Getenv(childEnv) == t.Name()
}

// childCommand returns the path, the arguments, and the environment that run
// the test binary as the child process of the self-test t. The child runs
// only t. It gets args after the flag that selects t. t must be a top-level
// test, because the child runs the same function with the same name.
func childCommand(t *testing.T, args ...string) (path string, argv, env []string) {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	argv = append([]string{"-test.run=^" + t.Name() + "$"}, args...)
	return path, argv, []string{childEnv + "=" + t.Name()}
}
