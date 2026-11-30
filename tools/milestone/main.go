// Command milestone runs every completion condition of a milestone and of all
// milestones before it. It runs from a clean working tree and fails when any
// condition fails, or when a condition leaves the working tree changed.
//
// Usage:
//
//	go run ./tools/milestone [-group <group>] [-results <directory>] [-untimed] <number>
//
// Each condition is in one group. Without -group, the command runs every
// condition, and so decides whether the milestone is complete. With -group,
// it runs only the conditions of that group. The groups can then run at the
// same time, each on its own machine. The groups are:
//
//	static          the conditions that need no test
//	test-release    the tests of the release build
//	test-osmiatest  the tests of the test-only build
//	check           the conditions that read the results of these tests
//	completion      the completion run of the verification harness, and the
//	                condition that reads its result
//
// -results names the directory of the results of the tests. A group that
// runs tests writes its results to a file in the directory, and a later run
// of another group reads them there. Without -results, the results go to a
// temporary directory, which the command removes.
//
// -untimed says that the machine has no cache of the build. The tests then
// run while the packages build, and take longer. So the times of the tests
// of this run do not count for the condition that limits the time of a test.
// A run of the tests with -untimed marks its results in the directory, for
// the group that reads them.
package main

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// step is one completion condition. A step with argv passes when its command
// exits with 0. A step with tests passes when the tests pass. A step with
// check passes when check passes on the results of the tests.
type step struct {
	name  string
	group group
	argv  []string
	tests *tests
	check func(*testResults) error
}

// readsResults reports whether the step reads the results of the tests.
func (s step) readsResults() bool {
	return s.check != nil || slices.ContainsFunc(s.argv, func(a string) bool { return strings.Contains(a, resultsArg) })
}

// group names a part of the steps that runs without the other parts. Only
// the group of the checks needs something from other groups: the results of
// the tests of the two builds.
type group string

// The groups. Each step is in one of them.
const (
	// groupStatic holds the steps that need no result of a test.
	groupStatic group = "static"
	// groupTestRelease holds the run of the tests of the release build.
	groupTestRelease group = "test-release"
	// groupTestOnly holds the run of the tests of the test-only build.
	groupTestOnly group = "test-osmiatest"
	// groupCheck holds the steps that read the results of the tests of the
	// two builds.
	groupCheck group = "check"
	// groupCompletion holds the completion run of the verification harness,
	// and the step that reads its result.
	groupCompletion group = "completion"
)

// groups holds every group.
var groups = []group{groupStatic, groupTestRelease, groupTestOnly, groupCheck, groupCompletion}

// tests is one run of the tests of some packages. The run writes its results
// to the file of its group in the directory of the results, as "go test
// -json" writes them. A group has one run at most. A step with resultsArg or
// check reads the results of every run, in the order of the runs in the
// steps. When two runs have the same test, the outcome of the later run
// counts.
type tests struct {
	// tags is the value of -tags. It is "" for the release build.
	tags string
	// packages are the patterns of the packages.
	packages []string
	// flags are more flags of "go test".
	flags []string
	// args are the flags of the test binaries.
	args []string
}

// argv returns the command of the run. The command has -count=1, so that "go
// test" runs each test, and gives no result from its cache. A result from the
// cache is the result of an earlier tree when a test has an input that "go
// test" does not see, such as a binary that the test builds.
func (t tests) argv() []string {
	argv := []string{"go", "test", "-json", "-count=1"}
	if t.tags != "" {
		argv = append(argv, "-tags", t.tags)
	}
	argv = append(argv, t.flags...)
	argv = append(argv, t.packages...)
	if len(t.args) > 0 {
		argv = append(append(argv, "-args"), t.args...)
	}
	return argv
}

// resultsArg stands in argv for the path of the file of the results of the
// tests.
const resultsArg = "{test-results}"

// module is the path of the Go module.
const module = "github.com/osmiadb/osmia"

// testOnlyTag is the build tag of the test-only build.
const testOnlyTag = "osmiatest"

// The packages of the two runs of the tests.
var (
	// everyPackage names the packages of each Go module of the repository.
	everyPackage = []string{"./...", "./api/go/...", "./sdk/go/..."}
	// taggedPackages names the packages whose tests the test-only build
	// builds from other files than the release build. The run of the tests
	// of the test-only build runs only them: the tests of every other
	// package are the same tests in both builds, and the run of the release
	// build has run them.
	taggedPackages = []string{"./cmd/...", "./internal/...", "./test/..."}
)

// The packages whose tests the checks of the steps name.
const (
	conformancePackage  = module + "/test/conformance"
	boundaryPackage     = module + "/test/boundary"
	harnessPackage      = module + "/test/harness"
	recoveryPackage     = module + "/test/recovery"
	leaderTimePackage   = module + "/test/leadertime"
	walPackage          = module + "/internal/loglayer/wal"
	stateMachinePackage = module + "/internal/statemachine"
	defgenPackage       = module + "/tools/defgen"
	milestonePackage    = module + "/tools/milestone"
)

// slowLimit is the longest time of a test that is not in slowTests, in
// seconds. The runs of the tests of the conditions have no race detector.
const slowLimit = 5

// slowTests are the tests that can take more than slowLimit seconds on a
// runner of CI, each with the reason. An entry also stands for the subtests
// of its test. A test that takes about slowLimit seconds is in the list too,
// because its time changes with the load of the runner.
var slowTests = []slowTest{
	{harnessPackage, "TestShortRun", "it is the short run of the verification harness: the load and the faults of each fixed seed and of one new seed"},
	{harnessPackage, "TestCompletionRun", "it is the completion run of the verification harness"},
	{harnessPackage, "TestRunFaultsReportsAnIgnoredFailedFsync", "it runs 40 write failures, each with child processes, because less than a quarter of them meet the defect"},
	{defgenPackage, "TestGenerateFreshTree", "it runs defgen as a program, and one run starts go tool four times"},
	{defgenPackage, "TestCheckFailsWhenAProtoFileChanges", "it runs defgen as a program, and one run starts go tool four times"},
	{milestonePackage, "TestTheTestOnlyBuildChangesNoPackageThatItsRunLeavesOut", "it runs go list five times on every package of the repository"},
	{milestonePackage, "TestTheGroupsTogetherRunEveryStep", "it runs go test three times, one after the other"},
}

// steps holds the completion conditions that each milestone adds. A milestone
// also runs the conditions of every milestone before it.
var steps = [][]step{
	0: {
		{name: "build the osmia binary", group: groupStatic, argv: []string{"go", "build", "-trimpath", "-o", "bin/osmia", "./cmd/osmia"}},
		{name: "lint the Protobuf files", group: groupStatic, argv: []string{"go", "tool", "buf", "lint"}},
		{name: "build the Protobuf files", group: groupStatic, argv: []string{"go", "tool", "buf", "build"}},
		{name: "build the public Go code", group: groupStatic, argv: []string{"go", "build", "./api/go/..."}},
		{name: "check the generated outputs", group: groupStatic, argv: []string{"go", "run", "./tools/defgen", "-check"}},
		{name: "check the links of the documents", group: groupStatic, argv: []string{"go", "run", "./tools/doccheck"}},
		{name: "extract the items of every list", group: groupStatic, argv: []string{"go", "run", "./tools/specaudit", "lists"}},
		{name: "check the rule ledger", group: groupStatic, argv: []string{"go", "run", "./tools/specaudit", "check", "-milestone", "0"}},
		{name: "check the list items against the implementation", group: groupStatic, argv: []string{"go", "run", "./tools/specaudit", "coverage", "-milestone", "0"}},
		{name: "run the tests", group: groupTestRelease, tests: &tests{packages: everyPackage}},
	},
	1: {
		// The rule ledger names the conformance tests and other tests of
		// the repository, such as the boundary tests and the tests of the
		// tools. The run of the tests of milestone 0 gives the results of
		// every test of the release build. specaudit tells the conformance
		// tests by their package. The ledger also names tests that inject
		// faults through the ports of the test-only build, so the results
		// hold the tests of that build too. Where a test runs in both
		// builds, the outcome of the test-only build counts.
		{name: "run the tests of the test-only build", group: groupTestOnly, tests: &tests{tags: testOnlyTag, packages: taggedPackages}},
		{name: "check the rule ledger with the results of the tests", group: groupCheck, argv: []string{"go", "run", "./tools/specaudit", "check", "-milestone", "1", "-test-results", resultsArg}},
		{name: "check the list items with the results of the tests", group: groupCheck, argv: []string{"go", "run", "./tools/specaudit", "coverage", "-milestone", "1", "-test-results", resultsArg}},
		// The scale check: the number of log lines at info or higher does not
		// grow with the number of requests, and an idle server repeats no line.
		{name: "check the scale", group: groupCheck, check: passed(conformancePackage, "TestScaleLogLinesDoNotGrowWithRequests", "TestScaleIdleServerDoesNotRepeatLogLines")},
		// The output check of EL-1, EL-2, and EL-4 is a conformance test that
		// runs after every other conformance test, on the output of all of
		// them.
		{name: "check the output of every test", group: groupCheck, check: passed(conformancePackage, "TestOutputCheckOfEveryTest")},
		// A test that takes more than slowLimit seconds is in slowTests with
		// the reason. The check reads the times of the tests of the two
		// builds, so it runs after both runs.
		{name: "check that each slow test has its reason in the list of the slow tests", group: groupCheck, check: notSlow(slowLimit, slowTests)},
	},
	2: {
		{name: "check the rule ledger with the results of the tests", group: groupCheck, argv: []string{"go", "run", "./tools/specaudit", "check", "-milestone", "2", "-test-results", resultsArg}},
		{name: "check the list items with the results of the tests", group: groupCheck, argv: []string{"go", "run", "./tools/specaudit", "coverage", "-milestone", "2", "-test-results", resultsArg}},
		{name: "check that the boundary tests pass on both Log Layers", group: groupCheck, check: passedOnEach(boundaryPackage, "mem", "wal")},
		// The stops at every boundary of the writes and the syncs of a fixed
		// scenario. Each entry of the scenario has a table difference, and
		// some have events. Every stop keeps each committed entry (TX-1),
		// and keeps each entry whole or not at all (TX-2).
		{name: "check TX-1 and TX-2 per entry at every point of a stop", group: groupCheck, check: passed(recoveryPackage, "TestRecoversFromACrashAtEveryBoundaryOfTheCheckpoint")},
		{name: "check that the WAL keeps its committed entries at every point of a stop", group: groupCheck, check: passed(walPackage, "TestRecoversFromACrashAtEveryBoundary")},
		// The stop check of EL-3, after a failed write and after corrupted
		// data. One of the tests checks a torn tail, which is not
		// corrupted data.
		{name: "run the stop check", group: groupCheck, check: passed(harnessPackage, "TestStopCheckOnCorruptedData", "TestStopCheckDoesNotStopOnATornTail", "TestStopCheckOnFaultsOfTheDisk", "TestStopCheckOnFaultsOfTheStorageLayers")},
		// The replay check: the state from the empty state and from a
		// snapshot has the state digest of the run.
		{name: "run the replay check", group: groupCheck, check: passed(harnessPackage, "TestShortRun", "TestRunReplaysFromASnapshot")},
		{name: "check that the State Machine recovers from the snapshot and the WAL", group: groupCheck, check: passed(recoveryPackage, "TestRecoversFromTheSnapshotAndTheWAL")},
		{name: "check that the leader time does not go back across a clock that goes back and a restart (TX-7)", group: groupCheck, check: passed(leaderTimePackage, "TestLeaderTimeDoesNotGoBackAcrossClockJumpsAndRestarts")},
		{name: "check that a build skips a field of the encoding that it does not know and builds the same state", group: groupCheck, check: passed(stateMachinePackage, "TestDecodeEntrySkipsATestOnlyFieldAndBuildsTheSameState")},
		// The check of the verification harness itself: with a defect of the
		// test-only build that breaks one invariant, the harness reports a
		// violation of that invariant under the load of the completion run.
		{name: "check that the verification harness reports a defect of each invariant", group: groupCheck, check: passed(harnessPackage,
			"TestRunFaultsReportsACommitWithoutFsync",       // TX-1
			"TestRunFaultsReportsEventsWithoutTableChanges", // TX-2
			"TestRunFaultsReportsALeaderTimeThatGoesBack",   // TX-7
			"TestRunFaultsReportsAnIgnoredFailedFsync",      // EL-3
		)},
		// The completion run of the verification harness. With the flag
		// -completion, TestCompletionRun runs a new seed with the faults of
		// the completion size of the harness. The test checks that the
		// checkers find no violation and that every scene happened at least
		// once. Without the flag, the test is skipped. A skip of the test, or
		// a run without it, fails the next step.
		{name: "run the completion run of the verification harness", group: groupCompletion, tests: &tests{
			tags:     testOnlyTag,
			packages: []string{"./test/harness"},
			flags:    []string{"-timeout", "0", "-run", "^TestCompletionRun$"},
			args:     []string{"-completion"},
		}},
		{name: "check that the completion run passed", group: groupCompletion, check: passed(harnessPackage, "TestCompletionRun")},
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

// usage is the message for arguments that the command does not take.
const usage = "usage: go run ./tools/milestone [-group <group>] [-results <directory>] [-untimed] <number>"

func run(args []string) (err error) {
	flags := flag.NewFlagSet("milestone", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	groupName := flags.String("group", "", "")
	results := flags.String("results", "", "")
	untimed := flags.Bool("untimed", false, "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 1 {
		return errors.New(usage)
	}
	n, err := strconv.Atoi(flags.Arg(0))
	if err != nil || n < 0 || n >= len(steps) {
		return fmt.Errorf("milestone %q has no completion conditions; the known milestones are 0 to %d", flags.Arg(0), len(steps)-1)
	}
	g := group(*groupName)
	if g != "" && !slices.Contains(groups, g) {
		return fmt.Errorf("%q is not a group of completion conditions; the groups are %v", *groupName, groups)
	}
	// The files that the command makes are outside the working tree, so that
	// they do not make it unclean.
	scratch, err := os.MkdirTemp("", "osmia-milestone-")
	if err != nil {
		return fmt.Errorf("make a directory for the files of the run: %w", err)
	}
	defer func() {
		if rerr := os.RemoveAll(scratch); rerr != nil {
			err = errors.Join(err, fmt.Errorf("remove %s: %w", scratch, rerr))
		}
	}()
	if *results == "" {
		*results = filepath.Join(scratch, "results")
	}
	if err := os.MkdirAll(*results, 0o755); err != nil {
		return fmt.Errorf("make the directory of the results of the tests: %w", err)
	}
	r := &runner{steps: steps, results: *results, scratch: scratch, untimed: *untimed, clean: requireCleanTree, stdout: os.Stdout, stderr: os.Stderr}
	ran, err := r.run(n, g)
	if err != nil {
		return err
	}
	switch {
	case g == "":
		_, err = fmt.Fprintf(os.Stderr, "milestone: every completion condition of milestones 0 to %d passed\n", n)
	case ran == 0:
		_, err = fmt.Fprintf(os.Stderr, "milestone: the group %s has no completion condition in milestones 0 to %d\n", g, n)
	default:
		_, err = fmt.Fprintf(os.Stderr, "milestone: every completion condition of the group %s of milestones 0 to %d passed\n", g, n)
	}
	return err
}

// runner runs the steps of a table.
type runner struct {
	steps [][]step
	// results is the directory of the results of the tests. The run of the
	// tests of a group writes the file of the group there.
	results string
	// scratch is a directory for the file that gathers the results for one
	// step.
	scratch string
	// untimed says that the times of the tests of the runs of this runner
	// do not count. A run of the tests then marks its results.
	untimed bool
	// told holds the groups whose untimed results the runner has reported
	// on stderr.
	told map[group]bool
	// clean returns an error when the working tree is not clean. when says
	// at which point of the run, for the message.
	clean func(when string) error
	// stdout and stderr get the output of the commands of the steps. stderr
	// also gets the name of each step.
	stdout, stderr io.Writer
}

// run runs the steps of milestones 0 to n, in their order: the steps of the
// group g, or every step when g is "". It returns the number of steps that
// passed.
func (r *runner) run(n int, g group) (int, error) {
	if err := r.clean("before the first condition"); err != nil {
		return 0, err
	}
	if g == "" {
		// A run of every step reads only the results of its own runs of
		// the tests.
		for _, tg := range groups {
			for _, file := range []string{r.resultsFile(tg), r.untimedFile(tg)} {
				if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return 0, fmt.Errorf("remove the results of an earlier run: %w", err)
				}
			}
		}
	}
	ran := 0
	for m := 0; m <= n; m++ {
		for _, s := range r.steps[m] {
			if g != "" && s.group != g {
				continue
			}
			if err := r.runStep(m, s); err != nil {
				return ran, err
			}
			ran++
			if err := r.clean("after " + strconv.Quote(s.name)); err != nil {
				return ran, err
			}
		}
	}
	return ran, nil
}

// resultsFile returns the path of the file that holds the results of the run
// of the tests of the group g.
func (r *runner) resultsFile(g group) string {
	return filepath.Join(r.results, string(g)+".json")
}

// untimedFile returns the path of the file that marks the results of the run
// of the tests of the group g: the times of its tests do not count.
func (r *runner) untimedFile(g group) string {
	return filepath.Join(r.results, string(g)+".untimed")
}

// markTimes makes the mark of the results of the group g say whether the
// times of the tests of its run count.
func (r *runner) markTimes(g group) error {
	if !r.untimed {
		if err := os.Remove(r.untimedFile(g)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return os.WriteFile(r.untimedFile(g), []byte("The run of these tests had no cache of the build, so the times of its tests do not count.\n"), 0o600)
}

// gather writes the results of every run of the tests to one file, in the
// order of the runs in the steps, and returns its path. It leaves out a run
// that has no results in the directory of the results. It fails when no run
// has results. The events of a run whose results are marked as untimed have
// no times in the file.
func (r *runner) gather() (_ string, err error) {
	path := filepath.Join(r.scratch, "tests.json")
	out, err := os.Create(path)
	if err != nil {
		return "", fmt.Errorf("gather the results of the tests: %w", err)
	}
	defer func() {
		if cerr := out.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("gather the results of the tests: %w", cerr))
		}
	}()
	found := false
	for _, ss := range r.steps {
		for _, s := range ss {
			if s.tests == nil {
				continue
			}
			b, err := os.ReadFile(r.resultsFile(s.group))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err == nil {
				b, err = r.timesOf(s.group, b)
			}
			if err == nil {
				_, err = out.Write(b)
			}
			if err != nil {
				return "", fmt.Errorf("gather the results of the tests: %w", err)
			}
			found = true
		}
	}
	if !found {
		return "", fmt.Errorf("the directory %s has no results of the tests; run the groups of the tests with -results and the same directory first", r.results)
	}
	return path, nil
}

// timesOf returns the results b of the run of the tests of the group g as
// the steps read them: with no times when the results are marked as untimed.
func (r *runner) timesOf(g group, b []byte) ([]byte, error) {
	if _, err := os.Stat(r.untimedFile(g)); errors.Is(err, fs.ErrNotExist) {
		return b, nil
	} else if err != nil {
		return nil, err
	}
	if !r.told[g] {
		if _, err := fmt.Fprintf(r.stderr, "milestone: the run of the tests of the group %s had no cache of the build, so the times of its tests do not count\n", g); err != nil {
			return nil, err
		}
		if r.told == nil {
			r.told = map[group]bool{}
		}
		r.told[g] = true
	}
	return withoutTimes(b)
}

// withoutTimes returns the events of the output of "go test -json" in
// results, each one without the time of its test.
func withoutTimes(results []byte) ([]byte, error) {
	var out bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(results))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev map[string]jsontext.Value
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, fmt.Errorf("line %d of the results is not a test event of go test -json: %w", n, err)
		}
		delete(ev, "Elapsed")
		b, err := json.Marshal(ev, json.Deterministic(true))
		if err != nil {
			return nil, err
		}
		out.Write(b)
		out.WriteByte('\n')
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read the results of the tests: %w", err)
	}
	return out.Bytes(), nil
}

// runStep runs the step s of milestone m.
func (r *runner) runStep(m int, s step) error {
	if _, err := fmt.Fprintf(r.stderr, "milestone %d: %s\n", m, s.name); err != nil {
		return err
	}
	// gathered is the path of the file with the results of the tests, for a
	// step that reads them.
	var gathered string
	if s.readsResults() {
		var err error
		if gathered, err = r.gather(); err != nil {
			return fmt.Errorf("milestone %d condition %q: %w", m, s.name, err)
		}
	}
	if s.check != nil {
		res, err := readTestResults(gathered)
		if err != nil {
			return fmt.Errorf("milestone %d condition %q: %w", m, s.name, err)
		}
		if err := s.check(res); err != nil {
			return fmt.Errorf("milestone %d condition %q failed: %w", m, s.name, err)
		}
		return nil
	}
	var argv []string
	if s.tests != nil {
		argv = s.tests.argv()
	} else {
		for _, a := range s.argv {
			argv = append(argv, strings.ReplaceAll(a, resultsArg, gathered))
		}
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout = r.stdout
	cmd.Stderr = r.stderr
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var f *os.File
	if s.tests != nil {
		if err := r.markTimes(s.group); err != nil {
			return fmt.Errorf("milestone %d condition %q: mark the results: %w", m, s.name, err)
		}
		var err error
		if f, err = os.OpenFile(r.resultsFile(s.group), os.O_WRONLY|os.O_TRUNC|os.O_CREATE, 0o600); err != nil {
			return fmt.Errorf("milestone %d condition %q: open the file of the results: %w", m, s.name, err)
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
		if s.tests != nil {
			return fmt.Errorf("milestone %d condition %q failed: %w%s", m, s.name, err, failedTests(r.resultsFile(s.group)))
		}
		return fmt.Errorf("milestone %d condition %q failed: %w", m, s.name, err)
	}
	return nil
}

// testEvent is one line of the output of "go test -json". Elapsed is the time
// of a test that ended, in seconds.
type testEvent struct {
	Action  string  `json:"Action"`
	Package string  `json:"Package"`
	Test    string  `json:"Test"`
	Output  string  `json:"Output"`
	Elapsed float64 `json:"Elapsed"`
}

// testID names a test by its package and its name. The name is empty for the
// package itself.
type testID struct{ pkg, name string }

func (id testID) String() string {
	if id.name == "" {
		return id.pkg
	}
	return id.pkg + "." + id.name
}

// testResults holds the outcome of each test, the output of each test, and
// the time of each test in seconds. When the results have a test more than
// one time, the time is the longest one.
type testResults struct {
	outcome map[testID]string
	output  map[testID][]string
	seconds map[testID]float64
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
	r := &testResults{outcome: map[testID]string{}, output: map[testID][]string{}, seconds: map[testID]float64{}}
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
		// An event without a test is an event of the package, such as the
		// output of a test binary that does not start.
		id := testID{pkg: ev.Package, name: ev.Test}
		switch ev.Action {
		case "pass", "fail", "skip":
			r.outcome[id] = ev.Action
			r.seconds[id] = max(r.seconds[id], ev.Elapsed)
		case "output":
			r.output[id] = append(r.output[id], ev.Output)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read the results of the tests: %w", err)
	}
	return r, nil
}

// passed returns a check that passes when each named test of the package pkg
// passed. A test that was skipped or did not run fails the check.
func passed(pkg string, names ...string) func(*testResults) error {
	return func(r *testResults) error {
		var errs []error
		for _, name := range names {
			if err := r.wantPass(testID{pkg: pkg, name: name}); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
}

// passedOnEach returns a check that passes when the package pkg has a test,
// and each test of pkg passed with a subtest for each of names that passed.
// The boundary tests have a subtest for each Log Layer.
func passedOnEach(pkg string, names ...string) func(*testResults) error {
	return func(r *testResults) error {
		var tests []string
		for id := range r.outcome {
			if id.pkg == pkg && id.name != "" && !strings.Contains(id.name, "/") {
				tests = append(tests, id.name)
			}
		}
		if len(tests) == 0 {
			return fmt.Errorf("no test of %s ran", pkg)
		}
		slices.Sort(tests)
		var errs []error
		for _, test := range tests {
			if err := r.wantPass(testID{pkg: pkg, name: test}); err != nil {
				errs = append(errs, err)
			}
			for _, name := range names {
				if err := r.wantPass(testID{pkg: pkg, name: test + "/" + name}); err != nil {
					errs = append(errs, err)
				}
			}
		}
		return errors.Join(errs...)
	}
}

// wantPass returns an error unless the test id passed.
func (r *testResults) wantPass(id testID) error {
	switch got := r.outcome[id]; got {
	case "pass":
		return nil
	case "":
		return fmt.Errorf("the test %s did not run", id)
	default:
		return fmt.Errorf("the test %s ended with %s, want pass", id, got)
	}
}

// slowTest is a test that can take more than the limit of the time of a
// test, with the reason.
type slowTest struct {
	pkg, name string
	reason    string
}

// notSlow returns a check that passes when no test took more than limit
// seconds, other than the tests of slow and their subtests. So a test that
// is slow has a reason that a reader can find. The check also fails when
// slow names a test that the results do not have, so that the list holds no
// name of a test that is gone.
//
// The time of a test with subtests that run one after the other has their
// times. So the check reports a test and its subtests one time, with the
// part that took the longest.
func notSlow(limit float64, slow []slowTest) func(*testResults) error {
	return func(r *testResults) error {
		listed := map[testID]bool{}
		var errs []error
		for _, s := range slow {
			id := testID{pkg: s.pkg, name: s.name}
			listed[id] = true
			if _, ok := r.outcome[id]; !ok {
				errs = append(errs, fmt.Errorf("the list of the slow tests names %s, and the results have no such test; remove it from slowTests, or give it the new name of the test", id))
			}
		}
		// slowest holds, for each test that is not in the list, its part that
		// took the longest: the test, or one of its subtests.
		slowest := map[testID]testID{}
		for id, seconds := range r.seconds {
			if id.name == "" || seconds <= limit {
				continue
			}
			top, _, _ := strings.Cut(id.name, "/")
			test := testID{pkg: id.pkg, name: top}
			if listed[test] {
				continue
			}
			if was, ok := slowest[test]; !ok || seconds > r.seconds[was] || seconds == r.seconds[was] && id.name < was.name {
				slowest[test] = id
			}
		}
		tests := slices.SortedFunc(maps.Keys(slowest), func(a, b testID) int { return strings.Compare(a.String(), b.String()) })
		for _, test := range tests {
			part := slowest[test]
			errs = append(errs, fmt.Errorf("the test %s took %.1f s, and a test that is not in the list of the slow tests takes %g s at most; make it faster, or add %s to slowTests with the reason", part, r.seconds[part], limit, test))
		}
		return errors.Join(errs...)
	}
}

// failedTests returns the output of the tests and of the packages that
// failed in the file of the results at path, for the message of the error. It
// returns "" when it cannot read the file.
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
