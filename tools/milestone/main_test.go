package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/testkit/leakcheck"
)

func TestMain(m *testing.M) {
	os.Exit(leakcheck.Run(m))
}

const results = `{"Action":"start","Package":"github.com/osmiadb/osmia/test/conformance"}
{"Action":"run","Package":"github.com/osmiadb/osmia/test/conformance","Test":"TestA"}
{"Action":"output","Package":"github.com/osmiadb/osmia/test/conformance","Test":"TestA","Output":"ok\n"}
{"Action":"pass","Package":"github.com/osmiadb/osmia/test/conformance","Test":"TestA"}
{"Action":"skip","Package":"github.com/osmiadb/osmia/test/conformance","Test":"TestB"}
{"Action":"output","Package":"github.com/osmiadb/osmia/test/conformance","Test":"TestC","Output":"broken\n"}
{"Action":"fail","Package":"github.com/osmiadb/osmia/test/conformance","Test":"TestC"}
{"Action":"fail","Package":"github.com/osmiadb/osmia/test/conformance"}
{"Action":"pass","Package":"github.com/osmiadb/osmia/test/other","Test":"TestE"}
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
	const out = `{"Action":"output","Package":"github.com/osmiadb/osmia/test/harness","Output":"flag provided but not defined: -completion-kills\n"}
{"Action":"fail","Package":"github.com/osmiadb/osmia/test/harness"}
`
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := failedTests(path, tests{}); !strings.Contains(got, "FAIL: github.com/osmiadb/osmia/test/harness\n") || !strings.Contains(got, "-completion-kills") {
		t.Errorf("failedTests = %q, want the package and its output", got)
	}
}

func TestFailedTestsGivesTheCommandThatRepeatsTheOrderOfAFailedPackage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tests.json")
	const out = `{"Action":"output","Package":"github.com/osmiadb/osmia/test/harness","Output":"-test.shuffle 1234\n"}
{"Action":"output","Package":"github.com/osmiadb/osmia/test/harness","Test":"TestA","Output":"broken\n"}
{"Action":"fail","Package":"github.com/osmiadb/osmia/test/harness","Test":"TestA"}
{"Action":"fail","Package":"github.com/osmiadb/osmia/test/harness"}
`
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	run := tests{tags: "osmiatest", packages: []string{"./test/..."}, flags: []string{"-run", "^TestA$"}, args: []string{"-completion"}}
	const want = `
--- FAIL: github.com/osmiadb/osmia/test/harness
-test.shuffle 1234
to run the tests of github.com/osmiadb/osmia/test/harness again in the same order: go test -count=1 -shuffle=1234 -tags osmiatest -run ^TestA$ github.com/osmiadb/osmia/test/harness -args -completion

--- FAIL: github.com/osmiadb/osmia/test/harness.TestA
broken
`
	if got := failedTests(path, run); got != want {
		t.Errorf("failedTests = %q, want %q", got, want)
	}
}

func TestPassedOnEachNeedsEachTestToPassOnEachName(t *testing.T) {
	const pkg = "github.com/osmiadb/osmia/test/boundary"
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

func TestRanOnEachConfigurationNeedsEachScenarioToPassOnEachConfiguration(t *testing.T) {
	const pkg = "github.com/osmiadb/osmia/test/conformance"
	event := func(action, test string) string {
		return `{"Action":"` + action + `","Package":"` + pkg + `","Test":"` + test + `"}` + "\n"
	}
	both := event("pass", "TestA/grpc,in-memory") + event("pass", "TestA/http-json,single-node") + event("pass", "TestA") +
		event("pass", "TestB/cases/in-memory") + event("pass", "TestB/cases/single-node") + event("pass", "TestB/cases") + event("pass", "TestB") +
		event("pass", "TestC/grpc,high-availability") + event("pass", "TestC") +
		event("pass", "TestDisk/single-node") + event("pass", "TestDisk")
	only := []oneConfigurationTest{{pkg, "TestDisk", "it reads the files of the data directory"}}
	for _, tc := range []struct {
		name    string
		results string
		want    string
	}{
		{"every scenario passed on each configuration", both, ""},
		{"no scenario ran on a configuration", event("pass", "TestA/grpc") + event("pass", "TestDisk"), ""},
		{"a scenario ran on one configuration", both + event("pass", "TestE/grpc,in-memory") + event("pass", "TestE/http-json,in-memory"), "TestE passed on [in-memory] and not on [single-node]"},
		{"a scenario of a subtest ran on one configuration", both + event("pass", "TestF/cases/single-node"), "TestF/cases passed on [single-node] and not on [in-memory]"},
		{"a scenario was skipped on a configuration", both + event("pass", "TestE/in-memory") + event("skip", "TestE/single-node"), "TestE passed on [in-memory] and not on [single-node]"},
		{"a scenario failed on a configuration", both + event("pass", "TestE/in-memory") + event("fail", "TestE/single-node"), "TestE passed on [in-memory] and not on [single-node]"},
		{"a test of the list is gone", strings.ReplaceAll(both, "TestDisk", "TestDisk2"), "names " + pkg + ".TestDisk, and the results have no such test"},
		{"a test of another package ran on one configuration", both + strings.ReplaceAll(event("pass", "TestE/in-memory"), pkg, pkg+"/other"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseTestResults(strings.NewReader(tc.results))
			if err != nil {
				t.Fatal(err)
			}
			err = ranOnEachConfiguration(pkg, []string{"in-memory", "single-node"}, only)(r)
			if tc.want == "" {
				if err != nil {
					t.Errorf("ranOnEachConfiguration = %v, want nil", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("ranOnEachConfiguration = %v, want an error with %q", err, tc.want)
			}
		})
	}
}

func TestRanInEachSendModeNeedsEachScenarioToPassWithInteractiveTransactionsOrToGiveAReason(t *testing.T) {
	const pkg = "github.com/osmiadb/osmia/test/conformance"
	event := func(action, test string) string {
		return `{"Action":"` + action + `","Package":"` + pkg + `","Test":"` + test + `"}` + "\n"
	}
	output := func(test, line string) string {
		return `{"Action":"output","Package":"` + pkg + `","Test":"` + test + `","Output":"    matrix_test.go:202: ` + line + `\n"}` + "\n"
	}
	skipped := func(test, reason string) string {
		return output(test, batchOnlyLine+reason) + event("skip", test)
	}
	both := event("pass", "TestA/grpc,in-memory,batch") + event("pass", "TestA/grpc,in-memory,interactive") + event("pass", "TestA/http-json,in-memory,batch") + event("pass", "TestA") +
		event("pass", "TestB/cases/grpc,batch") + event("pass", "TestB/cases/grpc,interactive") + event("pass", "TestB/cases") + event("pass", "TestB") +
		event("pass", "TestC/grpc,single-node,batch") + skipped("TestC/grpc,single-node,interactive", "it sends emits") + event("pass", "TestC") +
		event("pass", "TestD/grpc,in-memory") + event("pass", "TestD")
	for _, tc := range []struct {
		name    string
		results string
		want    string
		counts  string
	}{
		{"each scenario ran in each mode or gave a reason", both, "", "2 ran with batches and with interactive transactions, and 1 ran only with batches"},
		{"no scenario ran with interactive transactions", event("pass", "TestA/grpc,in-memory,batch") + skipped("TestA/grpc,in-memory,interactive", "it sends emits"), "no scenario of " + pkg + " passed with interactive transactions", "0 ran with batches and with interactive transactions, and 1 ran only"},
		{"a scenario has no combination with interactive transactions", both + event("pass", "TestE/grpc,in-memory,batch"), pkg + ".TestE/grpc,in-memory,batch passed, and " + pkg + ".TestE/grpc,in-memory,interactive did not pass", ""},
		{"a combination failed with interactive transactions", both + event("pass", "TestE/grpc,batch") + event("fail", "TestE/grpc,interactive"), "TestE/grpc,interactive did not pass", ""},
		{"a combination was skipped for another reason", both + event("pass", "TestE/grpc,batch") + output("TestE/grpc,interactive", "the server is gone") + event("skip", "TestE/grpc,interactive"), "TestE/grpc,interactive did not pass", ""},
		{"a combination was skipped with no reason", both + event("pass", "TestE/grpc,batch") + skipped("TestE/grpc,interactive", ""), "TestE/grpc,interactive did not pass", ""},
		{"an entry point sends only batches", both + event("pass", "TestE/http-json,single-node,batch"), "", ""},
		{"a test of another package ran only with batches", both + strings.ReplaceAll(event("pass", "TestE/grpc,batch"), pkg, pkg+"/other"), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseTestResults(strings.NewReader(tc.results))
			if err != nil {
				t.Fatal(err)
			}
			err = ranInEachSendMode(pkg, batchEntryPoints)(r)
			if tc.want == "" {
				if err != nil {
					t.Errorf("ranInEachSendMode = %v, want nil", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("ranInEachSendMode = %v, want an error with %q", err, tc.want)
			}
			if tc.counts == "" {
				return
			}
			if got := sendModeCounts(pkg, batchEntryPoints)(r); len(got) != 1 || !strings.Contains(got[0], tc.counts) {
				t.Errorf("sendModeCounts = %q, want one line with %q", got, tc.counts)
			}
		})
	}
}

// TestEachTestOnOneConfigurationHasAReason checks the list of the scenarios
// on one configuration: each entry names a conformance test, not a subtest,
// one time, and gives the reason.
func TestEachTestOnOneConfigurationHasAReason(t *testing.T) {
	seen := map[testID]bool{}
	for _, o := range oneConfiguration {
		id := testID{pkg: o.pkg, name: o.name}
		if o.pkg != conformancePackage || !strings.HasPrefix(o.name, "Test") || strings.Contains(o.name, "/") {
			t.Errorf("the entry %s of oneConfiguration does not name a conformance test, without a subtest", id)
		}
		if seen[id] {
			t.Errorf("oneConfiguration has %s two times", id)
		}
		seen[id] = true
		if len(strings.Fields(o.reason)) < 3 {
			t.Errorf("the entry %s of oneConfiguration has the reason %q, want a sentence that says why the scenario runs on one configuration", id, o.reason)
		}
	}
}

// slowEvent returns the event of a test that ended, with its time in seconds.
func slowEvent(pkg, action, test string, seconds float64) string {
	return fmt.Sprintf(`{"Action":%q,"Package":%q,"Test":%q,"Elapsed":%g}`+"\n", action, pkg, test, seconds)
}

func TestTooSlowWarnsOfEachTestOverTheLimitThatIsNotInTheList(t *testing.T) {
	const pkg, other = "github.com/osmiadb/osmia/test/sample", "github.com/osmiadb/osmia/test/other"
	event := slowEvent
	list := []slowTest{{pkg, "TestSlow", "it has a reason"}}
	base := event(pkg, "pass", "TestSlow", 9) + event(pkg, "pass", "TestFast", 0.5) + event(pkg, "pass", "", 9.5)
	for _, tc := range []struct {
		name    string
		results string
		// want holds a part of each warning.
		want []string
	}{
		{"each test over the limit is in the list", base, nil},
		{"a test at the limit", base + event(pkg, "pass", "TestAtTheLimit", 5), nil},
		{"a subtest of a test in the list", base + event(pkg, "pass", "TestSlow/part", 8), nil},
		{
			"a test over the limit that is not in the list",
			base + event(pkg, "pass", "TestNew", 5.5),
			[]string{"the test " + pkg + ".TestNew took 5.5 s, and the limit of a test that is not in the list of the slow tests is 5 s; if most runs are over the limit, make the test faster, or add " + pkg + ".TestNew to slowTests of tools/milestone with the reason"},
		},
		{
			"a subtest over the limit of a test that is not",
			base + event(pkg, "pass", "TestNew/a", 1) + event(pkg, "pass", "TestNew/b", 7.5) + event(pkg, "pass", "TestNew", 0),
			[]string{"the test " + pkg + ".TestNew/b took 7.5 s, and the limit of a test that is not in the list of the slow tests is 5 s; if most runs are over the limit, make the test faster, or add " + pkg + ".TestNew to slowTests of tools/milestone with the reason"},
		},
		{
			"a test over the limit with a subtest over the limit",
			base + event(pkg, "pass", "TestNew/a", 6) + event(pkg, "pass", "TestNew", 6.5),
			[]string{"the test " + pkg + ".TestNew took 6.5 s"},
		},
		{
			"a test that two runs have",
			base + event(pkg, "pass", "TestTwice", 6) + event(pkg, "pass", "TestTwice", 1),
			[]string{"the test " + pkg + ".TestTwice took 6.0 s"},
		},
		{
			"a test over the limit that failed",
			base + event(pkg, "fail", "TestNew", 6),
			[]string{"the test " + pkg + ".TestNew took 6.0 s"},
		},
		{
			"two tests over the limit",
			base + event(pkg, "pass", "TestB", 6) + event(pkg, "pass", "TestA", 7),
			[]string{"the test " + pkg + ".TestA took 7.0 s", "the test " + pkg + ".TestB took 6.0 s"},
		},
		{
			"a test of another package with the name of a test in the list",
			base + event(other, "pass", "TestSlow", 9),
			[]string{"the test " + other + ".TestSlow took 9.0 s"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseTestResults(strings.NewReader(tc.results))
			if err != nil {
				t.Fatal(err)
			}
			got := tooSlow(5, list)(r)
			if len(got) != len(tc.want) {
				t.Fatalf("tooSlow gives %d warnings, want %d with %q:\n%s", len(got), len(tc.want), tc.want, strings.Join(got, "\n"))
			}
			for i, want := range tc.want {
				if !strings.Contains(got[i], want) {
					t.Errorf("warning %d is %q, want it to have %q", i, got[i], want)
				}
			}
		})
	}
}

func TestResultsHaveWantsATestForEachNameOfTheList(t *testing.T) {
	const pkg, other = "github.com/osmiadb/osmia/test/sample", "github.com/osmiadb/osmia/test/other"
	event := slowEvent
	list := []slowTest{{pkg, "TestSlow", "it has a reason"}, {pkg, "TestSlower", "it has a reason too"}}
	both := event(pkg, "pass", "TestSlow", 9) + event(pkg, "pass", "TestSlower", 20)
	for _, tc := range []struct {
		name    string
		results string
		// want holds a part of the message of each failure. The check
		// passes when it is empty.
		want []string
	}{
		{"each test of the list passed", both, nil},
		// The time of a test of the list is not a failure, and no time of
		// another test is.
		{"a test that is not in the list took long", both + event(pkg, "pass", "TestNew", 600), nil},
		{"a test of the list was skipped", event(pkg, "skip", "TestSlow", 0) + event(pkg, "pass", "TestSlower", 20), nil},
		{"a test of the list failed", event(pkg, "fail", "TestSlow", 9) + event(pkg, "pass", "TestSlower", 20), nil},
		{
			"the results do not have one test of the list",
			event(pkg, "pass", "TestSlow", 9) + event(pkg, "pass", "TestFast", 0.5),
			[]string{"the list of the slow tests names " + pkg + ".TestSlower, and the results have no such test; remove it from slowTests, or give it the new name of the test"},
		},
		{
			"the results have only a subtest and a test of another package with the name",
			event(pkg, "pass", "TestSlow/part", 9) + event(other, "pass", "TestSlow", 9) + event(pkg, "pass", "TestSlower", 20),
			[]string{"the list of the slow tests names " + pkg + ".TestSlow, and the results have no such test"},
		},
		{
			"the results have no test of the list",
			event(pkg, "pass", "TestFast", 0.5),
			[]string{"names " + pkg + ".TestSlow, and", "names " + pkg + ".TestSlower, and"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseTestResults(strings.NewReader(tc.results))
			if err != nil {
				t.Fatal(err)
			}
			err = resultsHave(list)(r)
			if len(tc.want) == 0 {
				if err != nil {
					t.Errorf("resultsHave = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("resultsHave = nil, want an error with %q", tc.want)
			}
			failures := strings.Split(err.Error(), "\n")
			if len(failures) != len(tc.want) {
				t.Errorf("resultsHave reports %d failures, want %d:\n%v", len(failures), len(tc.want), err)
			}
			for i, want := range tc.want {
				if i < len(failures) && !strings.Contains(failures[i], want) {
					t.Errorf("failure %d is %q, want it to have %q", i, failures[i], want)
				}
			}
		})
	}
}

// TestEachSlowTestHasAReason checks the list of the slow tests of the
// conditions: each entry names a test, not a subtest, one time, and gives
// the reason.
func TestEachSlowTestHasAReason(t *testing.T) {
	seen := map[testID]bool{}
	for _, s := range slowTests {
		id := testID{pkg: s.pkg, name: s.name}
		if !strings.HasPrefix(s.pkg, module+"/") || !strings.HasPrefix(s.name, "Test") || strings.Contains(s.name, "/") {
			t.Errorf("the entry %s of slowTests does not name a test of the repository, without a subtest", id)
		}
		if seen[id] {
			t.Errorf("slowTests has %s two times", id)
		}
		seen[id] = true
		if len(strings.Fields(s.reason)) < 3 {
			t.Errorf("the entry %s of slowTests has the reason %q, want a sentence that says why the test is slow", id, s.reason)
		}
	}
}

func TestParseTestResultsFailsOnALineThatIsNotAnEvent(t *testing.T) {
	if _, err := parseTestResults(strings.NewReader("ok\tp\t0.1s\n")); err == nil {
		t.Error("parseTestResults of the text output = nil, want an error")
	}
}

func TestARunOfTheTestsWritesJSONTakesNoResultFromTheCacheAndShufflesTheTests(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  tests
		want string
	}{
		{"the release build", tests{packages: []string{"./...", "./api/go/..."}}, "go test -json -count=1 -shuffle=on ./... ./api/go/..."},
		{
			"the test-only build, with flags of go test and of the test binary",
			tests{tags: "osmiatest", packages: []string{"./test/harness"}, flags: []string{"-run", "^TestA$"}, args: []string{"-completion"}},
			"go test -json -count=1 -shuffle=on -tags osmiatest -run ^TestA$ ./test/harness -args -completion",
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
// Such a command could take a result from the cache of "go test". Only a
// step with a check has warnings or measures, because the run asks for them
// where it runs the check.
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
			if s.warn != nil && s.check == nil {
				t.Errorf("the step %q of milestone %d has warnings and no check, so the run never asks for the warnings", s.name, m)
			}
			if s.show != nil && s.check == nil {
				t.Errorf("the step %q of milestone %d has measures and no check, so the run never asks for the measures", s.name, m)
			}
		}
	}
}

// TestTheTestOnlyBuildChangesNoPackageThatItsRunLeavesOut checks the reason
// for the short list of the packages of the run of the test-only build: each
// package that the run leaves out has its tests built from the same files in
// both builds. So the run of the release build has run the same tests.
func TestTheTestOnlyBuildChangesNoPackageThatItsRunLeavesOut(t *testing.T) {
	t.Parallel()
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

// samplePackage is the package of the tests that the sample steps run.
const samplePackage = module + "/tools/milestone/testdata/sample"

// sampleSteps returns a table with steps of every group: steps that need no
// result, the runs of the tests of the two builds, a step that reads their
// results, and a later run of the tests with the step that reads its result.
func sampleSteps() [][]step {
	command := []string{"go", "version"}
	sample := []string{"./testdata/sample"}
	return [][]step{
		0: {
			{name: "command of 0", group: groupStatic, argv: command},
			{name: "tests of the release build", group: groupTestRelease, tests: &tests{packages: sample}},
		},
		1: {
			{name: "tests of the test-only build", group: groupTestOnly, tests: &tests{tags: testOnlyTag, packages: sample}},
			{name: "check of the results", group: groupCheck, check: passed(samplePackage, "TestSample")},
			{name: "command of 1", group: groupStatic, argv: command},
		},
		2: {
			{name: "later tests", group: groupCompletion, tests: &tests{packages: sample, args: []string{"-late"}}},
			{name: "check of the later tests", group: groupCompletion, check: passed(samplePackage, "TestOnlyWithTheFlag")},
		},
	}
}

// sampleRunner returns a runner of table on new directories, with a working
// tree that is always clean. names gets the name of each step that the
// runner starts.
func sampleRunner(t *testing.T, table [][]step) (r *runner, names func() []string) {
	t.Helper()
	var stderr bytes.Buffer
	r = &runner{
		steps:   table,
		results: t.TempDir(),
		scratch: t.TempDir(),
		clean:   func(string) error { return nil },
		stdout:  io.Discard,
		stderr:  &stderr,
		getenv:  func(string) string { return "" },
	}
	return r, func() []string {
		var out []string
		for _, line := range strings.Split(stderr.String(), "\n") {
			if _, name, ok := strings.Cut(line, ": "); ok && strings.HasPrefix(line, "milestone ") {
				out = append(out, name)
			}
		}
		return out
	}
}

// stepNames returns the names of the steps of milestones 0 to n of table, in
// their order.
func stepNames(table [][]step, n int) []string {
	var out []string
	for _, ss := range table[:n+1] {
		for _, s := range ss {
			out = append(out, s.name)
		}
	}
	return out
}

func TestRunWithoutAGroupRunsEveryStepInOrder(t *testing.T) {
	t.Parallel()
	table := sampleSteps()
	r, names := sampleRunner(t, table)
	// A file of results of an earlier run is in the directory. The run does
	// not read it.
	if err := os.WriteFile(r.resultsFile(groupCompletion), []byte("not a result\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ran, err := r.run(2, "")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if want := stepNames(table, 2); ran != len(want) || !slices.Equal(names(), want) {
		t.Errorf("the run ran %d steps %q, want %q", ran, names(), want)
	}
}

// TestTheGroupsTogetherRunEveryStep runs the groups one after the other,
// each in a run of its own, on one directory of results. So the steps that
// read results read what the runs of the tests of other groups wrote.
func TestTheGroupsTogetherRunEveryStep(t *testing.T) {
	t.Parallel()
	table := sampleSteps()
	r, names := sampleRunner(t, table)
	for _, g := range groups {
		if _, err := r.run(2, g); err != nil {
			t.Fatalf("run of the group %s: %v", g, err)
		}
	}
	got, want := names(), stepNames(table, 2)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the groups together ran the steps %q, want each of %q one time", got, want)
	}
}

func TestRunOfAGroupRunsOnlyItsStepsUpToTheMilestone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		n    int
		g    group
		want []string
	}{
		{0, groupStatic, []string{"command of 0"}},
		{2, groupStatic, []string{"command of 0", "command of 1"}},
		{0, groupTestOnly, nil},
		{2, groupTestOnly, []string{"tests of the test-only build"}},
	} {
		t.Run(fmt.Sprintf("%s up to milestone %d", tc.g, tc.n), func(t *testing.T) {
			t.Parallel()
			r, names := sampleRunner(t, sampleSteps())
			ran, err := r.run(tc.n, tc.g)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if ran != len(tc.want) || !slices.Equal(names(), tc.want) {
				t.Errorf("the run ran %d steps %q, want %q", ran, names(), tc.want)
			}
		})
	}
}

// TestARunOfTheTestsReplacesTheResultsOfItsGroup runs the tests of a group
// two times on one directory of results. The second run runs no test. A step
// then does not find the results of the first run.
func TestARunOfTheTestsReplacesTheResultsOfItsGroup(t *testing.T) {
	t.Parallel()
	run := &tests{packages: []string{"./testdata/sample"}}
	r, _ := sampleRunner(t, [][]step{{
		{name: "tests", group: groupTestRelease, tests: run},
		{name: "check", group: groupCheck, check: passed(samplePackage, "TestSample")},
	}})
	if _, err := r.run(0, ""); err != nil {
		t.Fatalf("the first run: %v", err)
	}
	run.flags = []string{"-run", "^$"}
	if _, err := r.run(0, groupTestRelease); err != nil {
		t.Fatalf("the second run of the tests: %v", err)
	}
	if _, err := r.run(0, groupCheck); err == nil || !strings.Contains(err.Error(), ".TestSample did not run") {
		t.Errorf("the check after the second run = %v, want an error that TestSample did not run", err)
	}
}

func TestAStepThatReadsResultsFailsWithoutARunOfTheTests(t *testing.T) {
	t.Parallel()
	r, names := sampleRunner(t, sampleSteps())
	ran, err := r.run(2, groupCheck)
	if err == nil || !strings.Contains(err.Error(), "has no results of the tests") || !strings.Contains(err.Error(), r.results) {
		t.Errorf("run = %v, want an error that the directory %s has no results of the tests", err, r.results)
	}
	if want := []string{"check of the results"}; ran != 0 || !slices.Equal(names(), want) {
		t.Errorf("the run passed %d steps and started %q, want 0 and %q", ran, names(), want)
	}
}

func TestAFailedStepEndsTheRun(t *testing.T) {
	t.Parallel()
	failed := map[string]step{
		"a command":          {name: "the step that fails", group: groupStatic, argv: []string{"go", "tool", "a-tool-that-does-not-exist"}},
		"a run of the tests": {name: "the step that fails", group: groupStatic, tests: &tests{packages: []string{"./testdata/sample"}, args: []string{"-fail"}}},
		"a check":            {name: "the step that fails", group: groupStatic, check: passed(samplePackage, "TestOnlyWithTheFlag")},
	}
	for name, s := range failed {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			table := sampleSteps()
			table[1] = append([]step{table[1][0], s}, table[1][1:]...)
			r, names := sampleRunner(t, table)
			ran, err := r.run(2, "")
			if err == nil || !strings.Contains(err.Error(), `milestone 1 condition "the step that fails" failed`) {
				t.Fatalf("run = %v, want an error that names the step of milestone 1", err)
			}
			if name == "a run of the tests" {
				if !strings.Contains(err.Error(), "--- FAIL: "+samplePackage+".TestFailsWithTheFlag") {
					t.Errorf("the error does not name the test that failed: %v", err)
				}
				repeat := regexp.MustCompile(`\nto run the tests of ` + regexp.QuoteMeta(samplePackage) + ` again in the same order: go test -count=1 -shuffle=[0-9]+ ` + regexp.QuoteMeta(samplePackage) + ` -args -fail\n`)
				if !repeat.MatchString(err.Error()) {
					t.Errorf("the error does not give the command that runs the tests again in the same order: %v", err)
				}
			}
			if want := append(stepNames(table, 0), table[1][0].name, s.name); ran != len(want)-1 || !slices.Equal(names(), want) {
				t.Errorf("the run passed %d steps and started %q, want %d and %q", ran, names(), len(want)-1, want)
			}
		})
	}
}

// warnSteps returns a table with a run of the tests, a step that reads its
// results, gives each of warnings, and ends its check with failure, and a
// step after it.
func warnSteps(warnings []string, failure error) [][]step {
	return [][]step{{
		{name: "tests", group: groupTestRelease, tests: &tests{packages: []string{"./testdata/sample"}}},
		{name: "the step that warns", group: groupCheck, check: func(*testResults) error { return failure }, warn: func(*testResults) []string { return warnings }},
		{name: "the step after it", group: groupCheck, check: func(*testResults) error { return nil }},
	}}
}

// runChecks runs the group of the checks of table on the results events,
// which it writes as the results of the run of the tests of the release
// build. The run has the variables env in its environment. runChecks returns
// the number of steps that passed, the lines that the run wrote to stderr,
// and the error of the run.
func runChecks(t *testing.T, table [][]step, events string, env map[string]string) (ran int, lines []string, err error) {
	t.Helper()
	r, _ := sampleRunner(t, table)
	var stderr bytes.Buffer
	r.stderr = &stderr
	r.getenv = func(name string) string { return env[name] }
	if err := os.WriteFile(r.resultsFile(groupTestRelease), []byte(events), 0o600); err != nil {
		t.Fatal(err)
	}
	ran, err = r.run(len(table)-1, groupCheck)
	return ran, strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n"), err
}

func TestAWarningIsALineOfStderrAndDoesNotFailItsStep(t *testing.T) {
	ran, lines, err := runChecks(t, warnSteps([]string{"the first warning", "the second warning"}, nil), results, nil)
	if err != nil || ran != 2 {
		t.Fatalf("the run passed %d steps and returned %v, want 2 steps and no error", ran, err)
	}
	want := []string{
		"milestone 0: the step that warns",
		"milestone: warning: the first warning",
		"milestone: warning: the second warning",
		"milestone 0: the step after it",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("the run wrote the lines %q, want %q", lines, want)
	}
}

// TestAWarningInAJobOfGitHubActionsIsAnAnnotationAndALineOfTheJobSummary
// runs a step with two warnings in the environment of a job of GitHub
// Actions. The second warning has characters that mean something in a
// workflow command and in Markdown.
func TestAWarningInAJobOfGitHubActionsIsAnAnnotationAndALineOfTheJobSummary(t *testing.T) {
	summary := filepath.Join(t.TempDir(), "summary.md")
	if err := os.WriteFile(summary, []byte("a line of a step before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_STEP_SUMMARY": summary}
	warnings := []string{"the first warning", "50% of <b>TestA/a_b*</b> took `1.5` s\r\nand more"}
	ran, lines, err := runChecks(t, warnSteps(warnings, nil), results, env)
	if err != nil || ran != 2 {
		t.Fatalf("the run passed %d steps and returned %v, want 2 steps and no error", ran, err)
	}
	want := []string{
		"milestone 0: the step that warns",
		"::warning::the first warning",
		"::warning::50%25 of <b>TestA/a_b*</b> took `1.5` s%0D%0Aand more",
		"milestone 0: the step after it",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("the run wrote the lines %q, want %q", lines, want)
	}
	got, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	const wantSummary = "a line of a step before\n" +
		"- warning: the first warning\n" +
		"- warning: 50\\% of \\<b\\>TestA\\/a\\_b\\*\\<\\/b\\> took \\`1\\.5\\` s  and more\n"
	if string(got) != wantSummary {
		t.Errorf("the job summary is %q, want %q", got, wantSummary)
	}
}

// measureEvents are results in which the test TestM of the harness wrote two
// lines with purgeCostLine and one line without it, and passed.
const measureEvents = `{"Action":"output","Package":"github.com/osmiadb/osmia/test/harness","Test":"TestM","Output":"    completion_test.go:40: ` + purgeCostLine + `1 -> 10 *x*\n"}
{"Action":"output","Package":"github.com/osmiadb/osmia/test/harness","Test":"TestM","Output":"    completion_test.go:41: another line\n"}
{"Action":"output","Package":"github.com/osmiadb/osmia/test/harness","Test":"TestM","Output":"    completion_test.go:42: ` + purgeCostLine + `2 -> 20\n"}
{"Action":"pass","Package":"github.com/osmiadb/osmia/test/harness","Test":"TestM"}
`

// measureSteps returns a table with a run of the tests, a step that shows
// the lines of TestM with purgeCostLine and checks that TestM has one, and
// a step after it.
func measureSteps() [][]step {
	return [][]step{{
		{name: "tests", group: groupTestRelease, tests: &tests{packages: []string{"./testdata/sample"}}},
		{name: "the step that shows", group: groupCheck, check: hasLine(harnessPackage, "TestM", purgeCostLine), show: lines(harnessPackage, "TestM", purgeCostLine)},
		{name: "the step after it", group: groupCheck, check: func(*testResults) error { return nil }},
	}}
}

// TestAStepShowsItsMeasuresOnStderrAndInTheJobSummary runs a step that
// shows the lines of a test with a prefix, in the environment of a job of
// GitHub Actions. Each line is a line of stderr, without the place of the
// call of the log, and a line of the job summary.
func TestAStepShowsItsMeasuresOnStderrAndInTheJobSummary(t *testing.T) {
	summary := filepath.Join(t.TempDir(), "summary.md")
	env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_STEP_SUMMARY": summary}
	ran, lines, err := runChecks(t, measureSteps(), measureEvents, env)
	if err != nil || ran != 2 {
		t.Fatalf("the run passed %d steps and returned %v, want 2 steps and no error", ran, err)
	}
	want := []string{
		"milestone 0: the step that shows",
		"milestone: 1 -> 10 *x*",
		"milestone: 2 -> 20",
		"milestone 0: the step after it",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("the run wrote the lines %q, want %q", lines, want)
	}
	got, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	const wantSummary = "- 1 \\-\\> 10 \\*x\\*\n- 2 \\-\\> 20\n"
	if string(got) != wantSummary {
		t.Errorf("the job summary is %q, want %q", got, wantSummary)
	}
}

// TestAStepThatShowsAMeasureFailsWithoutItsLine runs the step that shows
// the lines of TestM on results in which TestM wrote no such line.
func TestAStepThatShowsAMeasureFailsWithoutItsLine(t *testing.T) {
	events := strings.ReplaceAll(measureEvents, purgeCostLine, "")
	ran, lines, err := runChecks(t, measureSteps(), events, nil)
	if err == nil || !strings.Contains(err.Error(), `milestone 0 condition "the step that shows" failed: the output of the test `+harnessPackage+`.TestM has no line with`) || ran != 0 {
		t.Errorf("the run passed %d steps and returned %v, want 0 steps and an error that names TestM", ran, err)
	}
	if want := []string{"milestone 0: the step that shows"}; !slices.Equal(lines, want) {
		t.Errorf("the run wrote the lines %q, want %q", lines, want)
	}
}

func TestAStepThatFailsGivesItsWarningsFirst(t *testing.T) {
	ran, lines, err := runChecks(t, warnSteps([]string{"the warning"}, errors.New("the check found a defect")), results, nil)
	if err == nil || !strings.Contains(err.Error(), `milestone 0 condition "the step that warns" failed: the check found a defect`) || ran != 0 {
		t.Errorf("the run passed %d steps and returned %v, want 0 steps and the error of the check", ran, err)
	}
	if want := []string{"milestone 0: the step that warns", "milestone: warning: the warning"}; !slices.Equal(lines, want) {
		t.Errorf("the run wrote the lines %q, want %q", lines, want)
	}
}

// TestARunFailsWhenItCannotAddAWarningToTheJobSummary gives the run a
// directory as the file of the job summary.
func TestARunFailsWhenItCannotAddAWarningToTheJobSummary(t *testing.T) {
	dir := t.TempDir()
	ran, lines, err := runChecks(t, warnSteps([]string{"the warning"}, nil), results, map[string]string{"GITHUB_STEP_SUMMARY": dir})
	if err == nil || !strings.Contains(err.Error(), `milestone 0 condition "the step that warns": add the warning to the job summary: `) || !strings.Contains(err.Error(), dir) || ran != 0 {
		t.Errorf("the run passed %d steps and returned %v, want 0 steps and an error that names the job summary and %s", ran, err, dir)
	}
	if want := []string{"milestone 0: the step that warns", "milestone: warning: the warning"}; !slices.Equal(lines, want) {
		t.Errorf("the run wrote the lines %q, want %q", lines, want)
	}
}

// TestTheStepOfTheSlowTestsWarnsOfATimeAndFailsOnANameThatNoTestHas runs the
// step of the list of the slow tests of the conditions. The results have a
// test that took long and is not in the list. The step passes with a
// warning. Without a test of the list in the results, the step fails.
func TestTheStepOfTheSlowTestsWarnsOfATimeAndFailsOnANameThatNoTestHas(t *testing.T) {
	const name = "check the list of the slow tests"
	i := slices.IndexFunc(steps[1], func(s step) bool { return s.name == name })
	if i < 0 {
		t.Fatalf("milestone 1 has no step %q", name)
	}
	table := [][]step{{
		{name: "tests", group: groupTestRelease, tests: &tests{packages: []string{"./testdata/sample"}}},
		steps[1][i],
	}}
	// Each test of the list took a minute, which gives no warning.
	var listed []string
	for _, s := range slowTests {
		listed = append(listed, slowEvent(s.pkg, "pass", s.name, 60))
	}
	long := slowEvent(harnessPackage, "pass", "TestThatIsNotInTheList", 60)
	warning := "the test " + harnessPackage + ".TestThatIsNotInTheList took 60.0 s, and the limit of a test that is not in the list of the slow tests is 5 s"

	ran, lines, err := runChecks(t, table, strings.Join(listed, "")+long, nil)
	if err != nil || ran != 1 {
		t.Errorf("with a test that took long, the run passed %d steps and returned %v, want 1 step and no error", ran, err)
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "milestone: warning: "+warning) {
		t.Errorf("with a test that took long, the run wrote the lines %q, want the name of the step and one warning with %q", lines, warning)
	}

	gone := testID{pkg: slowTests[0].pkg, name: slowTests[0].name}
	ran, lines, err = runChecks(t, table, strings.Join(listed[1:], "")+long, nil)
	if want := "the list of the slow tests names " + gone.String() + ", and the results have no such test"; err == nil || !strings.Contains(err.Error(), want) || ran != 0 {
		t.Errorf("without a test of the list, the run passed %d steps and returned %v, want 0 steps and an error with %q", ran, err, want)
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "milestone: warning: "+warning) {
		t.Errorf("without a test of the list, the run wrote the lines %q, want the name of the step and one warning with %q", lines, warning)
	}
}

func TestRunStopsWhenTheWorkingTreeIsNotClean(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// dirtyAt is the number of the call of clean that fails, from 1.
		dirtyAt int
		want    []string
	}{
		{"before the first step", 1, nil},
		{"after the first step", 2, []string{"command of 0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, names := sampleRunner(t, sampleSteps())
			calls := 0
			r.clean = func(when string) error {
				if calls++; calls == tc.dirtyAt {
					return errors.New("the working tree is not clean " + when)
				}
				return nil
			}
			_, err := r.run(2, "")
			if err == nil || !strings.Contains(err.Error(), "the working tree is not clean") {
				t.Errorf("run = %v, want the error of the working tree", err)
			}
			if !slices.Equal(names(), tc.want) {
				t.Errorf("the run started the steps %q, want %q", names(), tc.want)
			}
		})
	}
}

func TestRunRefusesArgumentsThatItDoesNotTake(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no milestone", nil, usage},
		{"two milestones", []string{"1", "2"}, usage},
		{"a flag that the command does not have", []string{"-all", "1"}, usage},
		{"a flag after the milestone", []string{"1", "-group", "static"}, usage},
		{"a milestone that is not a number", []string{"one"}, `milestone "one" has no completion conditions`},
		{"a milestone after the last one", []string{"99"}, `milestone "99" has no completion conditions`},
		{"a group that does not exist", []string{"-group", "tests", "1"}, `"tests" is not a group of completion conditions; the groups are [static test-release test-osmiatest check completion]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := run(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("run(%q) = %v, want an error with %q", tc.args, err, tc.want)
			}
		})
	}
}

// TestEachStepIsInTheGroupThatFitsIt checks what a run of one group relies
// on. A step of the group static reads no result. A group of the tests has
// only runs of the tests. A step of the group check reads results. A group
// has one run of the tests at most, because the run writes the file of the
// results of its group.
func TestEachStepIsInTheGroupThatFitsIt(t *testing.T) {
	runs := map[group]int{}
	for m, ss := range steps {
		for _, s := range ss {
			var wrong string
			switch s.group {
			case groupStatic:
				if s.tests != nil || s.check != nil {
					wrong = "it runs tests or reads their results"
				}
			case groupTestRelease, groupTestOnly:
				if s.tests == nil {
					wrong = "it is not a run of the tests"
				}
			case groupCheck:
				if s.check == nil {
					wrong = "it does not read the results of the tests"
				}
			case groupCompletion:
			default:
				wrong = fmt.Sprintf("the groups are %v", groups)
			}
			if wrong != "" {
				t.Errorf("the step %q of milestone %d is in the group %q, and %s", s.name, m, s.group, wrong)
			}
			if s.tests != nil {
				runs[s.group]++
			}
		}
	}
	for g, n := range runs {
		if n > 1 {
			t.Errorf("the group %s has %d runs of the tests, want 1 at most", g, n)
		}
	}
	for _, g := range groups {
		if !slices.ContainsFunc(slices.Concat(steps...), func(s step) bool { return s.group == g }) {
			t.Errorf("the group %s has no step", g)
		}
	}
}
