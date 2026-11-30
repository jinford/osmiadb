package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// helperArg is the first argument that makes the test binary run as a command
// of a step. See TestMain.
const helperArg = "milestone-test-helper"

// TestMain runs the tests. When the first argument is helperArg, the test
// binary is the command of a step that reads the results of the tests: it
// exits with 0 when the file at its last argument has a result of TestSample
// that passed.
func TestMain(m *testing.M) {
	if len(os.Args) < 2 || os.Args[1] != helperArg {
		os.Exit(m.Run())
	}
	r, err := readTestResults(os.Args[len(os.Args)-1])
	if err == nil {
		err = passed(samplePackage, "TestSample")(r)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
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
	if got := failedTests(path); !strings.Contains(got, "FAIL: github.com/osmiadb/osmia/test/harness\n") || !strings.Contains(got, "-completion-kills") {
		t.Errorf("failedTests = %q, want the package and its output", got)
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

func TestNotSlowWantsEachTestOverTheLimitInTheList(t *testing.T) {
	const pkg, other = "github.com/osmiadb/osmia/test/sample", "github.com/osmiadb/osmia/test/other"
	event := func(pkg, action, test string, seconds float64) string {
		return fmt.Sprintf(`{"Action":%q,"Package":%q,"Test":%q,"Elapsed":%g}`+"\n", action, pkg, test, seconds)
	}
	list := []slowTest{{pkg, "TestSlow", "it has a reason"}}
	base := event(pkg, "pass", "TestSlow", 9) + event(pkg, "pass", "TestFast", 0.5) + event(pkg, "pass", "", 9.5)
	for _, tc := range []struct {
		name    string
		results string
		// want holds a part of the message of each failure. The check
		// passes when it is empty.
		want []string
	}{
		{"each test over the limit is in the list", base, nil},
		{"a test at the limit", base + event(pkg, "pass", "TestAtTheLimit", 5), nil},
		{"a subtest of a test in the list", base + event(pkg, "pass", "TestSlow/part", 8), nil},
		{
			"a test over the limit that is not in the list",
			base + event(pkg, "pass", "TestNew", 5.5),
			[]string{"the test " + pkg + ".TestNew took 5.5 s, and a test that is not in the list of the slow tests takes 5 s at most; make it faster, or add " + pkg + ".TestNew to slowTests with the reason"},
		},
		{
			"a subtest over the limit of a test that is not",
			base + event(pkg, "pass", "TestNew/a", 1) + event(pkg, "pass", "TestNew/b", 7.5) + event(pkg, "pass", "TestNew", 0),
			[]string{"the test " + pkg + ".TestNew/b took 7.5 s, and a test that is not in the list of the slow tests takes 5 s at most; make it faster, or add " + pkg + ".TestNew to slowTests with the reason"},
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
		{
			"a test in the list that the results do not have",
			event(pkg, "pass", "TestFast", 0.5),
			[]string{"the list of the slow tests names " + pkg + ".TestSlow, and the results have no such test"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseTestResults(strings.NewReader(tc.results))
			if err != nil {
				t.Fatal(err)
			}
			err = notSlow(5, list)(r)
			if len(tc.want) == 0 {
				if err != nil {
					t.Errorf("notSlow = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("notSlow = nil, want an error with %q", tc.want)
			}
			failures := strings.Split(err.Error(), "\n")
			if len(failures) != len(tc.want) {
				t.Errorf("notSlow reports %d failures, want %d:\n%v", len(failures), len(tc.want), err)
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
// result, the runs of the tests of the two builds, steps that read their
// results through a check and through resultsArg, and a later run of the
// tests with the step that reads its result.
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
			{name: "command with the results", group: groupCheck, argv: []string{os.Args[0], helperArg, resultsArg}},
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

// TestARunOfTheTestsWithoutACacheMarksItsResults runs the tests of a group
// as untimed.
func TestARunOfTheTestsWithoutACacheMarksItsResults(t *testing.T) {
	t.Parallel()
	r, _ := sampleRunner(t, sampleSteps())
	r.untimed = true
	if _, err := r.run(0, groupTestRelease); err != nil {
		t.Fatalf("the run without a cache: %v", err)
	}
	if _, err := os.Stat(r.untimedFile(groupTestRelease)); err != nil {
		t.Errorf("after a run of the tests without a cache, the results have no mark: %v", err)
	}
}

// TestARunOfTheTestsWithACacheTakesTheMarkAway checks what a run of the
// tests does with the mark before it starts its command: a run with a cache
// removes the mark of an earlier run, and leaves a directory with no mark as
// it is.
func TestARunOfTheTestsWithACacheTakesTheMarkAway(t *testing.T) {
	r, _ := sampleRunner(t, sampleSteps())
	mark := r.untimedFile(groupTestRelease)
	r.untimed = true
	if err := r.markTimes(groupTestRelease); err != nil {
		t.Fatalf("mark the results of a run without a cache: %v", err)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatalf("the results of a run without a cache have no mark: %v", err)
	}
	r.untimed = false
	for range 2 {
		if err := r.markTimes(groupTestRelease); err != nil {
			t.Fatalf("mark the results of a run with a cache: %v", err)
		}
		if _, err := os.Stat(mark); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("after a run of the tests with a cache, Stat of the mark = %v, want that it does not exist", err)
		}
	}
}

// TestARunOfEveryStepRemovesTheMarksOfEarlierRuns leaves the mark of an
// earlier run of a group that the run does not reach.
func TestARunOfEveryStepRemovesTheMarksOfEarlierRuns(t *testing.T) {
	t.Parallel()
	r, _ := sampleRunner(t, sampleSteps())
	mark := r.untimedFile(groupTestOnly)
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.run(0, ""); err != nil {
		t.Fatalf("run: %v", err)
	}
	if _, err := os.Stat(mark); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after a run of every step, Stat of the mark of an earlier run = %v, want that it does not exist", err)
	}
}

// TestTheTimesOfARunWithoutACacheDoNotCount gives the steps the results of
// two runs. Both have a test that took 9 s. The results of one run are
// marked as untimed, and the step does not get the time of its test.
func TestTheTimesOfARunWithoutACacheDoNotCount(t *testing.T) {
	const output = "a line with a tab\tand a quote \"\n"
	results := func(test string) []byte {
		return fmt.Appendf(nil, `{"Action":"output","Package":%q,"Test":%q,"Output":%q}`+"\n"+`{"Action":"pass","Package":%q,"Test":%q,"Elapsed":9}`+"\n",
			samplePackage, test, output, samplePackage, test)
	}
	table := [][]step{{
		{name: "tests of the release build", group: groupTestRelease, tests: &tests{}},
		{name: "tests of the test-only build", group: groupTestOnly, tests: &tests{}},
	}}
	for _, tc := range []struct {
		name string
		// untimed holds the groups whose results are marked.
		untimed []group
		want    map[string]float64
	}{
		{"both runs had a cache", nil, map[string]float64{"TestOfRelease": 9, "TestOfTestOnly": 9}},
		{"the run of the release build had no cache", []group{groupTestRelease}, map[string]float64{"TestOfRelease": 0, "TestOfTestOnly": 9}},
		{"no run had a cache", []group{groupTestRelease, groupTestOnly}, map[string]float64{"TestOfRelease": 0, "TestOfTestOnly": 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := sampleRunner(t, table)
			for g, test := range map[group]string{groupTestRelease: "TestOfRelease", groupTestOnly: "TestOfTestOnly"} {
				if err := os.WriteFile(r.resultsFile(g), results(test), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, g := range tc.untimed {
				if err := os.WriteFile(r.untimedFile(g), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			path, err := r.gather()
			if err != nil {
				t.Fatalf("gather: %v", err)
			}
			res, err := readTestResults(path)
			if err != nil {
				t.Fatal(err)
			}
			for test, want := range tc.want {
				id := testID{pkg: samplePackage, name: test}
				if got := res.seconds[id]; got != want {
					t.Errorf("the step gets %g s for %s, want %g s", got, test, want)
				}
				// The other fields of the events are the same.
				if res.outcome[id] != "pass" || !slices.Equal(res.output[id], []string{output}) {
					t.Errorf("the step gets the outcome %q and the output %q for %s, want pass and %q", res.outcome[id], res.output[id], test, output)
				}
			}
			// The check of the slow tests reads these times.
			err = notSlow(5, nil)(res)
			if slow := len(tc.want) - len(tc.untimed); slow == 0 && err != nil {
				t.Errorf("notSlow = %v, want nil, because no time counts", err)
			} else if slow > 0 && (err == nil || len(strings.Split(err.Error(), "\n")) != slow) {
				t.Errorf("notSlow = %v, want %d failures", err, slow)
			}
		})
	}
}

func TestGatherFailsOnUntimedResultsThatAreNotEvents(t *testing.T) {
	r, _ := sampleRunner(t, [][]step{{{name: "tests", group: groupTestRelease, tests: &tests{}}}})
	if err := os.WriteFile(r.resultsFile(groupTestRelease), []byte("ok\tp\t0.1s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.untimedFile(groupTestRelease), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gather(); err == nil || !strings.Contains(err.Error(), "line 1 of the results is not a test event") {
		t.Errorf("gather = %v, want an error that line 1 is not a test event", err)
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
		"a command":            {name: "the step that fails", group: groupStatic, argv: []string{"go", "tool", "a-tool-that-does-not-exist"}},
		"a run of the tests":   {name: "the step that fails", group: groupStatic, tests: &tests{packages: []string{"./testdata/sample"}, args: []string{"-fail"}}},
		"a check":              {name: "the step that fails", group: groupStatic, check: passed(samplePackage, "TestOnlyWithTheFlag")},
		"a command of results": {name: "the step that fails", group: groupStatic, argv: []string{"go", "tool", "a-tool-that-does-not-exist", resultsArg}},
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
			if name == "a run of the tests" && !strings.Contains(err.Error(), "--- FAIL: "+samplePackage+".TestFailsWithTheFlag") {
				t.Errorf("the error does not name the test that failed: %v", err)
			}
			if want := append(stepNames(table, 0), table[1][0].name, s.name); ran != len(want)-1 || !slices.Equal(names(), want) {
				t.Errorf("the run passed %d steps and started %q, want %d and %q", ran, names(), len(want)-1, want)
			}
		})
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
		{"a group that does not exist, after the flag of a run without a cache", []string{"-untimed", "-group", "tests", "1"}, `"tests" is not a group of completion conditions`},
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
				if s.tests != nil || s.readsResults() {
					wrong = "it runs tests or reads their results"
				}
			case groupTestRelease, groupTestOnly:
				if s.tests == nil {
					wrong = "it is not a run of the tests"
				}
			case groupCheck:
				if !s.readsResults() {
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
