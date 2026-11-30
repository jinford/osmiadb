package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const results = `{"Action":"start","Package":"github.com/jinford/osmiadb/test/conformance"}
{"Action":"run","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestA"}
{"Action":"output","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestA","Output":"ok\n"}
{"Action":"pass","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestA"}
{"Action":"skip","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestB"}
{"Action":"output","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestC","Output":"broken\n"}
{"Action":"fail","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestC"}
{"Action":"fail","Package":"github.com/jinford/osmiadb/test/conformance"}
{"Action":"pass","Package":"github.com/jinford/osmiadb/test/other","Test":"TestE"}
`

func TestPassedNeedsEachTestToPass(t *testing.T) {
	r, err := parseTestResults(strings.NewReader(results))
	if err != nil {
		t.Fatal(err)
	}
	if err := passed(conformancePackage, "TestA")(r); err != nil {
		t.Errorf("passed(TestA) = %v, want nil", err)
	}
	// TestE passed, but it is not a conformance test.
	for _, name := range []string{"TestB", "TestC", "TestD", "TestE"} {
		if err := passed(conformancePackage, "TestA", name)(r); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("passed(TestA, %s) = %v, want an error that names %s", name, err, name)
		}
	}
	if got := r.output[testID{pkg: conformancePackage, name: "TestC"}]; len(got) != 1 || got[0] != "broken\n" {
		t.Errorf("the output of TestC is %q, want the line broken", got)
	}
}

func TestFailedTestsHasTheOutputOfAPackageThatDoesNotStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tests.json")
	const out = `{"Action":"output","Package":"github.com/jinford/osmiadb/test/harness","Output":"flag provided but not defined: -completion-kills\n"}
{"Action":"fail","Package":"github.com/jinford/osmiadb/test/harness"}
`
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := failedTests(path); !strings.Contains(got, "FAIL: github.com/jinford/osmiadb/test/harness\n") || !strings.Contains(got, "-completion-kills") {
		t.Errorf("failedTests = %q, want the package and its output", got)
	}
}

func TestPassedOnEachNeedsEachTestToPassOnEachName(t *testing.T) {
	const pkg = "github.com/jinford/osmiadb/test/boundary"
	event := func(action, test string) string {
		return `{"Action":"` + action + `","Package":"` + pkg + `","Test":"` + test + `"}` + "\n"
	}
	both := event("pass", "TestA/mem") + event("skip", "TestA/mem/restart") + event("pass", "TestA/wal") + event("pass", "TestA") +
		event("pass", "TestB/mem") + event("pass", "TestB/wal") + event("pass", "TestB")
	for _, tc := range []struct {
		name    string
		results string
		want    string
	}{
		{"every test passed on each name", both, ""},
		{"no test ran", strings.ReplaceAll(event("pass", "TestA"), pkg, pkg+"/other"), "no test"},
		{"a subtest failed", both + event("fail", "TestB/wal"), "TestB/wal"},
		{"a subtest did not run", event("pass", "TestA/mem") + event("pass", "TestA"), "TestA/wal"},
		{"a subtest was skipped", both + event("skip", "TestA/wal"), "TestA/wal"},
		{"a test failed", both + event("fail", "TestB"), "TestB ended"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseTestResults(strings.NewReader(tc.results))
			if err != nil {
				t.Fatal(err)
			}
			err = passedOnEach(pkg, "mem", "wal")(r)
			if tc.want == "" {
				if err != nil {
					t.Errorf("passedOnEach = %v, want nil", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("passedOnEach = %v, want an error that names %s", err, tc.want)
			}
		})
	}
}

func TestParseTestResultsFailsOnALineThatIsNotAnEvent(t *testing.T) {
	if _, err := parseTestResults(strings.NewReader("ok\tp\t0.1s\n")); err == nil {
		t.Error("parseTestResults of the text output = nil, want an error")
	}
}

func TestARunOfTheTestsWritesJSONAndTakesNoResultFromTheCache(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  tests
		want string
	}{
		{"the release build", tests{packages: []string{"./...", "./api/go/..."}}, "go test -json -count=1 ./... ./api/go/..."},
		{
			"the test-only build, with flags of go test and of the test binary",
			tests{tags: "osmiatest", packages: []string{"./test/harness"}, flags: []string{"-run", "^TestA$"}, args: []string{"-completion"}},
			"go test -json -count=1 -tags osmiatest -run ^TestA$ ./test/harness -args -completion",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := strings.Join(tc.run.argv(), " "); got != tc.want {
				t.Errorf("the command is %q, want %q", got, tc.want)
			}
		})
	}
}

// TestEachStepIsACommandARunOfTheTestsOrACheck checks that each step has
// one way to pass, and that no step has a command of "go test" of its own.
// Such a command could take a result from the cache of "go test".
func TestEachStepIsACommandARunOfTheTestsOrACheck(t *testing.T) {
	for m, ss := range steps {
		for _, s := range ss {
			kinds := 0
			for _, has := range []bool{len(s.argv) > 0, s.tests != nil, s.check != nil} {
				if has {
					kinds++
				}
			}
			if kinds != 1 {
				t.Errorf("the step %q of milestone %d has %d of a command, a run of the tests, and a check, want 1", s.name, m, kinds)
			}
			if len(s.argv) > 1 && s.argv[0] == "go" && s.argv[1] == "test" {
				t.Errorf("the step %q of milestone %d has the command %q, want a run of the tests", s.name, m, s.argv)
			}
		}
	}
}

// TestTheTestOnlyBuildChangesNoPackageThatItsRunLeavesOut checks the reason
// for the short list of the packages of the run of the test-only build: each
// package that the run leaves out has its tests built from the same files in
// both builds. So the run of the release build has run the same tests.
func TestTheTestOnlyBuildChangesNoPackageThatItsRunLeavesOut(t *testing.T) {
	// goList runs "go list" at the root of the repository.
	goList := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("go", append([]string{"list"}, args...)...)
		cmd.Dir = filepath.Join("..", "..")
		out, err := cmd.Output()
		if err != nil {
			stderr := ""
			if ee, ok := errors.AsType[*exec.ExitError](err); ok {
				stderr = string(ee.Stderr)
			}
			t.Fatalf("go list %s: %v\n%s", strings.Join(args, " "), err, stderr)
		}
		return string(out)
	}
	tagged := strings.Fields(goList(append([]string{"-tags", testOnlyTag}, taggedPackages...)...))
	every := strings.Fields(goList(everyPackage...) + goList(append([]string{"-tags", testOnlyTag}, everyPackage...)...))
	var leftOut []string
	for _, pkg := range every {
		if !slices.Contains(tagged, pkg) && !slices.Contains(leftOut, pkg) {
			leftOut = append(leftOut, pkg)
		}
	}
	if len(leftOut) == 0 {
		return
	}
	// The files of each package that the tests of the packages are built
	// from: the packages, their tests, and what they import.
	files := func(args ...string) []string {
		args = append(args, "-deps", "-test", "-f", "{{.ImportPath}} {{.GoFiles}} {{.CgoFiles}}")
		return strings.Split(goList(append(args, leftOut...)...), "\n")
	}
	release, testOnly := files(), files("-tags", testOnlyTag)
	var differ []string
	for _, line := range release {
		if !slices.Contains(testOnly, line) {
			differ = append(differ, "release build:   "+line)
		}
	}
	for _, line := range testOnly {
		if !slices.Contains(release, line) {
			differ = append(differ, "test-only build: "+line)
		}
	}
	if len(differ) > 0 {
		t.Errorf("the run of the tests of the test-only build leaves out the packages %q, and the two builds build their tests from other files; add their patterns to taggedPackages:\n%s",
			leftOut, strings.Join(differ, "\n"))
	}
}
