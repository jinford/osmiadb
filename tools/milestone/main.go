// Command milestone runs every completion condition of a milestone and of all
// milestones before it. It runs from a clean working tree and fails when any
// condition fails, or when a condition leaves the working tree changed.
//
// Usage:
//
//	go run ./tools/milestone <number>
package main

import (
	"bufio"
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// step is one completion condition. A step with argv passes when its command
// exits with 0. A step with check passes when check passes on the results of
// the tests.
type step struct {
	name string
	argv []string
	// results says that the command writes the output of "go test -json" of
	// the tests to its stdout. The output goes to the file of the results. A
	// later step reads the file through resultsArg or check.
	results bool
	check   func(*testResults) error
}

// resultsArg stands in argv for the path of the file of the results of the
// tests.
const resultsArg = "{test-results}"

// conformancePackage is the package of the conformance tests.
const conformancePackage = "github.com/jinford/osmiadb/test/conformance"

// steps holds the completion conditions that each milestone adds. A milestone
// also runs the conditions of every milestone before it.
var steps = [][]step{
	0: {
		{name: "build the osmia binary", argv: []string{"go", "build", "-trimpath", "-o", "bin/osmia", "./cmd/osmia"}},
		{name: "lint the Protobuf files", argv: []string{"go", "tool", "buf", "lint"}},
		{name: "build the Protobuf files", argv: []string{"go", "tool", "buf", "build"}},
		{name: "build the public Go code", argv: []string{"go", "build", "./api/go/..."}},
		{name: "check the generated outputs", argv: []string{"go", "run", "./tools/defgen", "-check"}},
		{name: "check the links of the documents", argv: []string{"go", "run", "./tools/doccheck"}},
		{name: "extract the items of every list", argv: []string{"go", "run", "./tools/specaudit", "lists"}},
		{name: "check the rule ledger", argv: []string{"go", "run", "./tools/specaudit", "check", "-milestone", "0"}},
		{name: "check the list items against the implementation", argv: []string{"go", "run", "./tools/specaudit", "coverage", "-milestone", "0"}},
		{name: "run the tests", argv: []string{"go", "test", "./...", "./api/go/...", "./sdk/go/..."}},
	},
	1: {
		// The rule ledger names the conformance tests and other tests of
		// the module, such as the boundary tests. So the results hold every
		// test of the module. specaudit tells the conformance tests by their
		// package.
		{name: "run the tests of the module, with the conformance tests", argv: []string{"go", "test", "-json", "./..."}, results: true},
		{name: "check the rule ledger with the results of the tests", argv: []string{"go", "run", "./tools/specaudit", "check", "-milestone", "1", "-test-results", resultsArg}},
		{name: "check the list items with the results of the tests", argv: []string{"go", "run", "./tools/specaudit", "coverage", "-milestone", "1", "-test-results", resultsArg}},
		{name: "run the tests of the test-only build", argv: []string{"go", "test", "-tags", "osmiatest", "./..."}},
		// The scale check: the number of log lines at info or higher does not
		// grow with the number of requests, and an idle server repeats no line.
		{name: "check the scale", check: passed("TestScaleLogLinesDoNotGrowWithRequests", "TestScaleIdleServerDoesNotRepeatLogLines")},
		// The output check of EL-1, EL-2, and EL-4 is a conformance test that
		// runs after every other conformance test, on the output of all of
		// them.
		{name: "check the output of every test", check: passed("TestOutputCheckOfEveryTest")},
	},
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if _, werr := fmt.Fprintf(os.Stderr, "milestone: %v\n", err); werr != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func run(args []string) (err error) {
	if len(args) != 1 {
		return errors.New("usage: go run ./tools/milestone <number>")
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n < 0 || n >= len(steps) {
		return fmt.Errorf("milestone %q has no completion conditions; the known milestones are 0 to %d", args[0], len(steps)-1)
	}
	if err := requireCleanTree("before the first condition"); err != nil {
		return err
	}
	// The results are outside the working tree, so that they do not make it
	// unclean.
	dir, err := os.MkdirTemp("", "osmia-milestone-")
	if err != nil {
		return fmt.Errorf("make a directory for the results of the tests: %w", err)
	}
	defer func() {
		if rerr := os.RemoveAll(dir); rerr != nil {
			err = errors.Join(err, fmt.Errorf("remove %s: %w", dir, rerr))
		}
	}()
	results := filepath.Join(dir, "tests.json")
	for m := 0; m <= n; m++ {
		for _, s := range steps[m] {
			if err := runStep(m, s, results); err != nil {
				return err
			}
			if err := requireCleanTree("after " + strconv.Quote(s.name)); err != nil {
				return err
			}
		}
	}
	_, err = fmt.Fprintf(os.Stderr, "milestone: every completion condition of milestones 0 to %d passed\n", n)
	return err
}

// runStep runs the step s of milestone m. results is the path of the file of
// the results of the tests.
func runStep(m int, s step, results string) error {
	if _, err := fmt.Fprintf(os.Stderr, "milestone %d: %s\n", m, s.name); err != nil {
		return err
	}
	if s.check != nil {
		r, err := readTestResults(results)
		if err != nil {
			return fmt.Errorf("milestone %d condition %q: %w", m, s.name, err)
		}
		if err := s.check(r); err != nil {
			return fmt.Errorf("milestone %d condition %q failed: %w", m, s.name, err)
		}
		return nil
	}
	argv := make([]string, len(s.argv))
	for i, a := range s.argv {
		argv[i] = strings.ReplaceAll(a, resultsArg, results)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var f *os.File
	if s.results {
		var err error
		if f, err = os.Create(results); err != nil {
			return fmt.Errorf("milestone %d condition %q: create the file of the results: %w", m, s.name, err)
		}
		cmd.Stdout = f
	}
	err := cmd.Run()
	if f != nil {
		if cerr := f.Close(); cerr != nil {
			return fmt.Errorf("milestone %d condition %q: close the file of the results: %w", m, s.name, cerr)
		}
	}
	if err != nil {
		if s.results {
			return fmt.Errorf("milestone %d condition %q failed: %w%s", m, s.name, err, failedTests(results))
		}
		return fmt.Errorf("milestone %d condition %q failed: %w", m, s.name, err)
	}
	return nil
}

// testEvent is one line of the output of "go test -json".
type testEvent struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
	Output  string `json:"Output"`
}

// testID names a test by its package and its name.
type testID struct{ pkg, name string }

func (id testID) String() string { return id.pkg + "." + id.name }

// testResults holds the outcome of each test, and the output of each test.
type testResults struct {
	outcome map[testID]string
	output  map[testID][]string
}

// readTestResults reads the file of the results of the tests.
func readTestResults(path string) (*testResults, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open the results of the tests: %w", err)
	}
	r, err := parseTestResults(f)
	if cerr := f.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("close the results of the tests: %w", cerr))
	}
	return r, err
}

// parseTestResults reads the output of "go test -json". It fails on a line
// that is not a test event.
func parseTestResults(rd io.Reader) (*testResults, error) {
	r := &testResults{outcome: map[testID]string{}, output: map[testID][]string{}}
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev testEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, fmt.Errorf("line %d of the results is not a test event of go test -json: %w", n, err)
		}
		if ev.Test == "" {
			continue
		}
		id := testID{pkg: ev.Package, name: ev.Test}
		switch ev.Action {
		case "pass", "fail", "skip":
			r.outcome[id] = ev.Action
		case "output":
			r.output[id] = append(r.output[id], ev.Output)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read the results of the tests: %w", err)
	}
	return r, nil
}

// passed returns a check that passes when each named conformance test
// passed. A test that was skipped or did not run fails the check.
func passed(names ...string) func(*testResults) error {
	return func(r *testResults) error {
		var errs []error
		for _, name := range names {
			switch got := r.outcome[testID{pkg: conformancePackage, name: name}]; got {
			case "pass":
			case "":
				errs = append(errs, fmt.Errorf("the conformance test %s did not run", name))
			default:
				errs = append(errs, fmt.Errorf("the conformance test %s ended with %s, want pass", name, got))
			}
		}
		return errors.Join(errs...)
	}
}

// failedTests returns the output of the tests that failed in the
// file of the results at path, for the message of the error. It returns ""
// when it cannot read the file.
func failedTests(path string) string {
	r, err := readTestResults(path)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for id, outcome := range r.outcome {
		if outcome != "fail" {
			continue
		}
		fmt.Fprintf(&b, "\n--- FAIL: %s\n%s", id, strings.Join(r.output[id], ""))
	}
	return b.String()
}

// requireCleanTree fails when tracked or untracked files differ from HEAD.
// Ignored files, such as the built binary, do not count.
func requireCleanTree(when string) error {
	out, err := exec.Command("git", "status", "--porcelain").Output()
	if err != nil {
		return fmt.Errorf("read the working tree status: %w", err)
	}
	if len(bytes.TrimSpace(out)) != 0 {
		return fmt.Errorf("the working tree is not clean %s:\n%s", when, out)
	}
	return nil
}
