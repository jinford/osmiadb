// Command milestone runs every completion condition of a milestone and of all
// milestones before it. It runs from a clean working tree and fails when any
// condition fails, or when a condition leaves the working tree changed.
//
// Usage:
//
//	go run ./tools/milestone [-group <group>] [-results <directory>] <number>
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
// A condition can give a warning, which does not fail the command: a test
// that took more than 5 seconds and is not in the list of the slow tests. The
// command writes each warning as a line to the standard error. In a job of
// GitHub Actions the line is a workflow command, which makes an annotation of
// the job, and the command adds a line to the job summary too.
//
// A condition can also give a measure that a person reads, and that has no
// limit to judge: the cost that the range deletions of PURGE TENANT add to
// the reads. The command writes it as a line to the standard error, and adds
// a line to the job summary in a job of GitHub Actions.
package main

import (
	"bufio"
	"bytes"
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
// check passes when check passes on the results of the tests. A step with
// check can have warn and show too. warn returns the warnings of the step:
// what the results tell a person, and what does not fail the step. show
// returns the measures of the step, which the results hold for a person to
// read, and which no check judges.
type step struct {
	name  string
	group group
	argv  []string
	tests *tests
	check func(*testResults) error
	warn  func(*testResults) []string
	show  func(*testResults) []string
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
// -json" writes them. A group has one run at most. A step with check reads
// the results of every run, in the order of the runs in the steps. When two
// runs have the same test, the outcome of the later run counts.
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
// test" does not see, such as a binary that the test builds. The command also
// has -shuffle=on, so that each test binary runs its tests in a random order.
// The test binary writes the seed of the order to the output of its package.
func (t tests) argv() []string {
	return t.command(true, "on")
}

// repeat returns the command that runs the tests of the package pkg of the
// run again, in the order that seed gives, with the output for a person.
func (t tests) repeat(pkg, seed string) string {
	t.packages = []string{pkg}
	return strings.Join(t.command(false, seed), " ")
}

// command returns the command of the run, with the output of go test -json
// when jsonOutput is true, and with shuffle as the value of -shuffle.
func (t tests) command(jsonOutput bool, shuffle string) []string {
	argv := []string{"go", "test"}
	if jsonOutput {
		argv = append(argv, "-json")
	}
	argv = append(argv, "-count=1", "-shuffle="+shuffle)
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
	walPackage          = module + "/internal/journal/wal"
	stateMachinePackage = module + "/internal/storage/statemachine"
	txnPackage          = module + "/internal/queryprocessor"
	defgenPackage       = module + "/tools/defgen"
	milestonePackage    = module + "/tools/milestone"
	leakcheckPackage    = module + "/internal/testkit/leakcheck"
	kvPackage           = module + "/internal/storage/kv"
	enginePackage       = kvPackage + "/internal/engine"
	manifestPackage     = kvPackage + "/internal/manifest"
	datafilePackage     = kvPackage + "/internal/datafile"
	valuefilePackage    = kvPackage + "/internal/valuefile"
	memtablePackage     = kvPackage + "/internal/memtable"
	blockPackage        = kvPackage + "/internal/block"
	basePackage         = kvPackage + "/internal/base"
	decimalPackage      = module + "/internal/queryprocessor/types/decimal"
)

// slowLimit is the limit of the time of a test that is not in slowTests, in
// seconds. A test over the limit gives a warning. The runs of the tests of
// the conditions have no race detector.
const slowLimit = 5

// slowTests are the tests that can take more than slowLimit seconds on a
// runner of CI, each with the reason. An entry also stands for the subtests
// of its test. A test that takes about slowLimit seconds is in the list too,
// because its time changes with the load of the runner.
var slowTests = []slowTest{
	{harnessPackage, "TestShortRun", "it is the short run of the verification harness: the load and the faults of each fixed seed and of one new seed"},
	{harnessPackage, "TestCompletionRun", "it is the completion run of the verification harness"},
	{harnessPackage, "TestRunFaultsReportsAnIgnoredFailedFsync", "it runs 40 write failures, each with child processes, because less than a quarter of them meet the defect"},
	{harnessPackage, "TestRunFaultsReportsASnapshotThatMissesTheLastCommit", "it runs 140 clock jumps, each on a server process, because about one run in four meets the defect"},
	{harnessPackage, "TestRunFaultsReportsAStatementThatRecordsItsFirstTableOnly", "it runs 150 clock jumps, each on a server process, because about one run in eleven meets the defect"},
	{conformancePackage, "TestOutputCheckOfEveryTest", "it waits for every other conformance test to end, and then checks their output"},
	{conformancePackage, "TestRunnerMatrixNames", "its scenarios run in parallel subtests, which wait for a place among the other parallel conformance tests"},
	{conformancePackage, "TestTheWritesOfATransactionHaveALimit", "it commits batches whose writes have 64 MiB, on each entry point and configuration"},
	{conformancePackage, "TestTheWritesOfIndexesCountInTheLimitOfATransaction", "it sends two batches whose rows and index entries have 64 MiB, on each configuration"},
	{conformancePackage, "TestTheHistoryOfTheCommittedWritesHasALimit", "it commits batches whose keys fill the history of the committed writes, two times on each configuration"},
	{conformancePackage, "TestAQueryThatHoldsItsSnapshotPastTheLimitGetsSnapshotExpiredAfterItsRows", "it reads results of more than 64 MiB with Query, on each entry point and configuration"},
	{conformancePackage, "TestARequestOverTheSizeLimitFails", "it sends requests of 64 MiB, on each entry point and configuration"},
	{conformancePackage, "TestTheCatalogHasAtMost64MiB", "it fills the catalog with 64 MiB of definitions, on each configuration"},
	{conformancePackage, "TestADropDoesNotCountTheRowsThatItDeletes", "it writes a table whose keys have more than 64 MiB before it drops the table"},
	{conformancePackage, "TestABatchAtTheLimitOfTheWritesMakesACheckpoint", "it commits a batch whose writes have 64 MiB, and waits for the checkpoint after it"},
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
		{name: "run the tests", group: groupTestRelease, tests: &tests{packages: everyPackage}},
	},
	1: {
		// The run of the tests of milestone 0 gives the results of every
		// test of the release build. The checks also name tests that
		// inject faults through the ports of the test-only build, so the
		// results hold the tests of that build too. Where a test runs in
		// both builds, the outcome of the test-only build counts.
		{name: "run the tests of the test-only build", group: groupTestOnly, tests: &tests{tags: testOnlyTag, packages: taggedPackages}},
		// The scale check: the number of log lines at info or higher does not
		// grow with the number of requests, and an idle server repeats no line.
		{name: "check the scale", group: groupCheck, check: passed(conformancePackage, "TestScaleLogLinesDoNotGrowWithRequests", "TestScaleIdleServerDoesNotRepeatLogLines")},
		// The output check of EL-1, EL-2, and EL-4 is a conformance test that
		// runs after every other conformance test, on the output of all of
		// them.
		{name: "check the output of every test", group: groupCheck, check: passed(conformancePackage, "TestOutputCheckOfEveryTest")},
		// The list of the slow tests. A name in slowTests that no test has
		// fails the step. A test that took more than slowLimit seconds and is
		// not in slowTests gives a warning, and does not fail the step: the
		// time of one test is several times longer in one run than in another,
		// with the load of the runner. The step reads the times of the tests
		// of the two builds, so it runs after both runs.
		{name: "check the list of the slow tests", group: groupCheck, check: resultsHave(slowTests), warn: tooSlow(slowLimit, slowTests)},
	},
	2: {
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
		// checkpoint has the state digest of the run.
		{name: "run the replay check", group: groupCheck, check: passed(harnessPackage, "TestShortRun", "TestRunReplaysFromACheckpoint")},
		{name: "check that the State Machine recovers from its checkpoint and the WAL", group: groupCheck, check: passed(recoveryPackage, "TestRecoversFromTheCheckpointAndTheWAL")},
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
	// The completion run of milestone 2 also runs the load of batches through
	// the public entries, and fails when a scene of milestone 3 did not
	// happen. So milestone 3 adds no run of its own.
	3: {
		{name: "check that the SQL examples of the documents parse", group: groupStatic, argv: []string{"go", "run", "./tools/doccheck", "-sql"}},
		{name: "check that each conformance scenario runs on --in-memory and on a single node that writes to disk", group: groupCheck, check: ranOnEachConfiguration(conformancePackage, configurations, oneConfiguration)},
		// The short run sends batches to a server through its public entries,
		// and checks the history and the state of each run with the checkers.
		{name: "check TX-1 and TX-2 per transaction, TX-3, TX-4, and TX-5 on a server", group: groupCheck, check: passed(harnessPackage, "TestShortRun")},
		// Each checker of milestone 3 gets a history or a state with a
		// violation, and reports it.
		{name: "check that each checker of milestone 3 reports a violation", group: groupCheck, check: passed(harnessPackage,
			"TestCheckTransactionsReportsASuccessWhoseMarkerIsNotCommitted", // TX-1
			"TestCheckTransactionsReportsAFailureWhoseMarkerIsCommitted",    // TX-2
			"TestCheckTransactionsReportsAnEntryWithAPartOfItsBatch",        // TX-2
			"TestCheckRemovedKeysReportsAKeyOfADroppedTable",                // TX-2
			"TestCheckSerialReportsACommittedBatchWithAnotherResult",        // TX-3
			"TestCheckSerialStateReportsARowThatTheSerialRunDoesNotWrite",   // TX-3
			"TestCheckTransactionsReportsAReadThatMissesAnEarlierSuccess",   // TX-4
			"TestCheckStateReportsANullInAColumnThatDoesNotAllowNull",       // TX-5
			"TestCheckStateReportsARowWhoseKeyIsNotAPrimaryKey",             // TX-5
		)},
		// The check of the verification harness itself: with a defect of the
		// test-only build that breaks one invariant of milestone 3, the
		// harness reports a violation of that invariant under the load of
		// the completion run.
		{name: "check that the verification harness reports a defect of each invariant of milestone 3", group: groupCheck, check: passed(harnessPackage,
			"TestRunFaultsReportsACommitWithoutAConflictCheck",       // TX-3
			"TestRunFaultsReportsASnapshotThatMissesTheLastCommit",   // TX-4
			"TestRunFaultsReportsANullInAColumnThatDoesNotAllowNull", // TX-5
		)},
		{name: "check with the virtual clock that a snapshot held past its limit expires", group: groupCheck, check: passed(conformancePackage,
			"TestABatchThatHoldsItsSnapshotPastTheLimitGetsSnapshotExpired",
			"TestAQueryThatHoldsItsSnapshotPastTheLimitGetsSnapshotExpiredAfterItsRows",
		)},
		// The scale check: a snapshot held for its whole limit while the
		// writes go on keeps old versions, and their disk grows at most ten
		// times when the writes are ten times faster.
		{name: "check the scale of the old versions under a held snapshot", group: groupCheck, check: passed(txnPackage, "TestScaleOldVersionsUnderAHeldSnapshot")},
		{name: "check that the space of a dropped table comes back", group: groupCheck, check: passed(conformancePackage, "TestScaleTheSpaceOfADroppedTableComesBack")},
	},
	// The design section of the storage engine is in the documents, and the
	// check of the links finds it from the roadmap. A maintainer approved it
	// when the change that added it merged.
	4: {
		{name: "check that no Go module of the repository requires Pebble", group: groupCheck, check: passed(milestonePackage, "TestNoGoModuleRequiresPebble", "TestFilesNamingFindsAModuleInAGoSum")},
		// The package internal/storage/kv holds the contract of the Store, and
		// its tests run on the storage engine of the module.
		{name: "check that the contract tests of internal/storage/kv pass on the storage engine", group: groupCheck, check: passedOnEach(kvPackage)},
		// The model tests record a list of operations, stop the disk at each
		// boundary of a write, a sync, a rename, and a remove of the storage
		// engine, and open the store again: it holds every batch up to the
		// last flush, and no part of a later batch.
		{name: "check that a stop at every write and sync of the storage engine keeps the batches up to the last flush, and no part of a batch", group: groupCheck, check: passed(kvPackage, "TestTheStoreMatchesTheModelAfterAStop", "TestTheModelTestFindsAFlushThatIsNotDurable")},
		// The random fates of the same stops keep or lose each change of a
		// name on its own. The test of the manifest leaves out each sync of a
		// directory, and the stops find the loss.
		{name: "check the stops with random fates, with no rule that keeps the changes of the names in their order", group: groupCheck, check: passed(manifestPackage, "TestAStopAtEachBoundaryLeavesTheOldOrTheNewState", "TestTheStopTestFindsEachMissingSync", "TestAnOpenAfterAStopOfTheProcessMakesItsStateDurable", "TestTheProcessStopTestFindsAnOpenThatDoesNotSync")},
		// The faults of the harness fail writes and syncs of the files of the
		// storage engine, in a flush and in a merge, fail reads of its data
		// files, and change bits of them: the DB stops as the design says
		// (EL-3). The owner goroutine of the store ends after the break.
		{name: "run the stop check after write failures, read errors, and corruption of the storage engine, with no goroutine of the engine left", group: groupCheck, check: func(r *testResults) error {
			return errors.Join(
				passed(harnessPackage, "TestShortRun", "TestStopCheckOnFaultsOfTheStorageLayers")(r),
				passed(kvPackage, "TestAFailureAtEachPlaceBreaksTheStore", "TestAFailedReadOnAnIdleStoreReachesTheOwner", "TestTheFailureTestFindsAnOwnerThatDoesNotReport")(r),
			)
		}},
		// With a defect of the test-only build that breaks one invariant of
		// the storage engine, the harness reports a violation of that
		// invariant under the faults of the completion run. SE-8 and SE-9 are
		// checked by the scale check and by the two runs below.
		{name: "check that the verification harness reports a defect of each invariant of the storage engine", group: groupCheck, check: passed(harnessPackage,
			"TestRunFaultsReportsAFlushThatDropsAnItem",          // SE-1
			"TestRunFaultsReportsASnapshotThatReadsLaterBatches", // SE-2
			"TestRunFaultsReportsAMergeThatKeepsAnOlderItem",     // SE-3
			"TestRunFaultsReportsASlicePastItsFile",              // SE-4
			"TestRunFaultsReportsFilesThatStayAfterTheirState",   // SE-5
			"TestRunFaultsReportsAReadThatSkipsChecksums",        // SE-6
			"TestRunFaultsReportsAReferenceToAMissingValueFile",  // SE-7
			"TestRunFaultsReportsADiskThatKeepsNoFailure",        // SE-10
			"TestRunFaultsReportsABoundOfTheRawBytes",            // SE-11
		)},
		// Each decoder of the bytes of the disk has a fuzz target that
		// reaches it, and go test runs the seeds of each target.
		{name: "check that each decoder of the bytes of the disk has a fuzz target", group: groupCheck, check: func(r *testResults) error {
			return errors.Join(
				passed(kvPackage, "TestEachDecoderOfTheDiskHasAFuzzTarget", "TestTheCheckOfTheDecodersFindsADecoderWithNoFuzzTarget")(r),
				passed(basePackage, "FuzzParseFileName", "FuzzDecodeValueRef")(r),
				passed(blockPackage, "FuzzUnseal", "FuzzDecodeData", "FuzzDecodeIndex")(r),
				passed(datafilePackage, "FuzzDecodeTail", "FuzzDecodeProperties", "FuzzDecodeBloom")(r),
				passed(valuefilePackage, "FuzzDecodeTail", "FuzzDecodeProperties", "FuzzDecodeTable")(r),
				passed(manifestPackage, "FuzzParseName", "FuzzDecode")(r),
				passed(memtablePackage, "FuzzDecodeMovedItem", "FuzzMovedReadsAsTheMemtable")(r),
			)
		}},
		{name: "check that no entry of internal/testkit/leakcheck allows a goroutine of the storage engine", group: groupCheck, check: passed(leakcheckPackage, "TestNoEntryAllowsAGoroutineOfTheStore")},
		// The scale check: on a server with no other write, after DROP TABLE,
		// the space comes back within the limit of the data directory, and no
		// file holds the bytes of a deleted row (SE-8). The defect of the
		// flush that records no time makes the check fail.
		{name: "check the scale of a dropped table: the space comes back, and no file keeps a deleted row (SE-8)", group: groupCheck, check: passed(conformancePackage, "TestScaleTheDataOfADroppedTableLeavesEveryFileWithinTheLimit", "TestTheCheckOfTheDroppedTableFindsAFlushThatRecordsNoDeletionTime")},
		{name: "check the storage engine against the model with every operation", group: groupCheck, check: passed(kvPackage, "TestTheStoreMatchesTheModel", "TestTheListsOfTheModelTestHaveEachOperation", "TestTheModelTestFindsAWrongRead")},
		{name: "check that two runs of the same operations make the same names (SE-9)", group: groupCheck, check: passed(enginePackage,
			"TestTwoRunsOfOneListMakeTheSameDisk",
			"TestTwoRunsWithMergesMakeTheSameDisk",
			"TestTwoRunsWithRewritesMakeTheSameDisk",
			"TestTwoRunsWithValueFilesMakeTheSameDisk",
			"TestTwoRunsWithMovedMemtablesMakeTheSameDisk",
			"TestTheComparisonOfTwoRunsFindsAnotherFile",
		)},
		// The harness changes a bit of a data file and records the file. A
		// stop with data_corrupted names that file, and a read with no stop
		// reads what it read before (SE-6).
		{name: "check that a changed byte stops the DB only where it changed, and never gives wrong data (SE-6)", group: groupCheck, check: func(r *testResults) error {
			return errors.Join(
				passed(harnessPackage, "TestShortRun", "TestRunFaultsReportsAReadThatSkipsChecksums")(r),
				passed(datafilePackage, "TestAChangeOfAnyByteNeverGivesAWrongItem", "TestTheCheckOfAChangedFileFindsAWrongRead")(r),
			)
		}},
		// The completion run of milestone 2 also runs the faults of the
		// storage engine, and fails when a scene of the engine did not happen:
		// a kill in a flush and in a merge, a merge of a narrowed file while
		// an older snapshot is open, a failure of a flush and of a merge, and
		// a read that returns after the failure.
		{name: "check that each scene of the storage engine happened in the completion run", group: groupCompletion, check: passed(harnessPackage, "TestCompletionRun")},
	},
	// TENANT BY, the tenant of a request, TRUNCATE TABLE, and PURGE TENANT.
	// The completion run of milestone 2 also runs the load of tenants on a
	// server, and fails when a scene of tenants did not happen. So milestone
	// 5 adds no run of its own.
	5: {
		// TN-1 and TN-2 for rows: the short run checks the history and the
		// state of each run on a server, and each checker reports a history
		// or a state with a violation. The checker of the removed keys also
		// covers the ranges of TRUNCATE TABLE and PURGE TENANT.
		{name: "check TN-1 and TN-2 for rows on a server", group: groupCheck, check: passed(harnessPackage, "TestShortRun")},
		{name: "check that each checker of tenants reports a violation", group: groupCheck, check: passed(harnessPackage,
			"TestCheckTransactionsReportsAReadOfAnotherTenant",     // TN-1
			"TestCheckTransactionsReportsAWriteOfAnotherTenant",    // TN-1
			"TestCheckTransactionsReportsATruncateOfAnotherTenant", // TN-1
			"TestCheckTransactionsReportsARowOfAPurgedTenant",      // TN-2
			"TestCheckRemovedKeysReportsARowThatATruncateLeaves",   // TX-2
			"TestCheckRemovedKeysReportsARowThatAPurgeLeaves",      // TX-2
			"TestTheChecksFindNoViolationInTheTenantScript",
		)},
		// The check of the verification harness itself: with a defect of the
		// test-only build that breaks TN-1 or TN-2, the harness reports a
		// violation of that invariant under the load of the completion run.
		{name: "check that the verification harness reports a defect of TN-1 and of TN-2", group: groupCheck, check: passed(harnessPackage,
			"TestRunFaultsReportsAStatementThatIgnoresItsTenant",   // TN-1
			"TestRunFaultsReportsAPurgeThatKeepsRowsOfLaterTables", // TN-2
		)},
		// Transactions of different tenants on a table with TENANT BY: two
		// batches that overlap commit both, and the metric of the conflicts
		// does not count them.
		{name: "check with the metric of the conflicts that transactions of different tenants do not conflict on a table with TENANT BY", group: groupCheck, check: passed(conformancePackage, "TestTransactionsOfDifferentTenantsDoNotConflictOnATableWithTenantBy")},
		// The scenes of tenants: batches of several tenants that overlap,
		// PURGE TENANT and a write of its tenant that overlap, a kill right
		// after PURGE TENANT, and a batch that writes a table with TENANT BY
		// and a table without it. TestCompletionRun fails when one of them
		// did not happen. At its end, it measures the cost that the range
		// deletions of PURGE TENANT add to the reads of a tenant that stays,
		// with ten times as many range deletions in the second measure. The
		// design gives no limit of the cost, so the step shows it, and does
		// not judge it.
		{name: "check that each scene of tenants happened in the completion run, and show the cost of the range deletions of PURGE TENANT", group: groupCompletion, check: func(r *testResults) error {
			return errors.Join(passed(harnessPackage, "TestCompletionRun")(r), hasLine(harnessPackage, "TestCompletionRun", purgeCostLine)(r))
		}, show: lines(harnessPackage, "TestCompletionRun", purgeCostLine)},
	},
	// Interactive transactions, idempotency keys, and osmia sql. The
	// completion run of milestone 2 also runs interactive transactions, cuts
	// of the connections of clients, and resends with keys, and fails when a
	// scene of them did not happen. So milestone 6 adds no run of its own.
	6: {
		// The runner of the conformance tests runs each scenario that sends
		// transactions once with batches and once with interactive
		// transactions, and fails the scenario when the two give different
		// outcomes. A scenario that runs only with batches names the reason.
		{name: "check that each conformance scenario gives the same result with interactive transactions", group: groupCheck, check: ranInEachSendMode(conformancePackage, batchEntryPoints), show: sendModeCounts(conformancePackage, batchEntryPoints)},
		{name: "check that an interactive transaction commits, aborts on a failure and on a conflict, and aborts when its client leaves", group: groupCheck, check: passed(conformancePackage,
			"TestAnInteractiveTransactionReadsItsOwnWritesAndCommits",
			"TestAFailedStatementAbortsTheInteractiveTransaction",
			"TestAConflictAbortsAnInteractiveTransactionWithTxConflict",
			"TestAnInteractiveTransactionAbortsWhenTheClientLeaves",
			"TestAnInteractiveTransactionAbortsAtTheDeadlineOfItsStream",
		)},
		{name: "check that a resend with an idempotency key gets the first response, with a batch and with an interactive transaction", group: groupCheck, check: passed(conformancePackage,
			"TestAResendWithARecordedKeyGetsTheFirstResponse",
			"TestTheKeyAndTheTTLFollowTheirRules",
			"TestTwoRequestsWithOneKeyAtTheSameTimeRunOnce",
			"TestAResendAfterTheTTLRunsAgain",
			"TestTheRemovalOfTheExpiredRecordsShowsInTheMetrics",
			"TestABeginWithARecordedKeyEndsWithTheFirstCommit",
			"TestABeginWaitsForATransactionWithItsKeyInProgress",
		)},
		// osmia sql reads a script, or a terminal, where each statement runs
		// when its ';' arrives. Each test checks the exit code.
		{name: "check osmia sql with a script and on a terminal, its common options, and its exit codes", group: groupCheck, check: passed(conformancePackage,
			"TestSQLRunsTheStatementsOfEachSource",
			"TestSQLStopsAtTheFirstFailure",
			"TestSQLTakesTheCommonOptionsFromTheEnvironment",
			"TestSQLFailsWithoutAServer",
			"TestSQLRefusesAnErrorInTheArguments",
			"TestSQLRefusesATransactionStatementThatDoesNotFit",
			"TestSQLScriptRunsInteractiveTransactions",
			"TestSQLScriptRollsBackAnOpenTransaction",
			"TestSQLBeginForTenant",
			"TestSQLInteractiveGoesOnAfterAFailure",
			"TestSQLInteractiveRollsBackAnOpenTransaction",
		)},
		// The short run sends interactive transactions, cuts connections of
		// clients, and resends requests with keys, and checks the history of
		// each run with the checkers. The script sends keyed requests to a
		// server, and the checks find no violation in its history.
		{name: "check TX-6, interactive transactions, cuts of connections, and resends with keys on a server", group: groupCheck, check: passed(harnessPackage,
			"TestShortRun",
			"TestRunFaultsInjectsTheCutsOfConnections",
			"TestTheScriptReplaysTheFirstResponseOfAKey",
		)},
		// Each checker gets a history with a violation, and reports it.
		{name: "check that each checker of interactive transactions and of idempotency keys reports a violation", group: groupCheck, check: passed(harnessPackage,
			"TestTransactionOutcomeFollowsWhatTheClientSent",
			"TestCheckSerialReportsACommittedInteractiveTransactionWithAnotherResult", // TX-3
			"TestCheckTransactionsReportsASendOfAKeyThatRanAgain",                     // TX-6
			"TestCheckTransactionsReportsAReplayThatIsNotTheFirstResponse",            // TX-6
			"TestCheckTransactionsReportsTheEffectsOfAKey",                            // TX-6
			"TestCheckTransactionsReportsAnEntryWithoutTheRecordOfItsKey",             // TX-6
			"TestCheckTransactionsReportsAReplayAfterTheTTL",                          // TX-6
		)},
		// The check of the verification harness itself: with a defect of the
		// test-only build that breaks TX-6, the harness reports a violation
		// of TX-6 under the load of the completion run.
		{name: "check that the verification harness reports a defect of TX-6", group: groupCheck, check: passed(harnessPackage, "TestRunFaultsReportsARecordOfAKeyThatTheLeaderIgnores")},
		// The scenes of interactive transactions and keys: a conflict of an
		// interactive transaction, a cut after CommitTx, a resend with the
		// same key after an unknown outcome, two requests with the same key
		// at once, a resend after the TTL, a begin that waits for a
		// transaction with its key in progress, and requests with the same
		// key in two tenants. TestCompletionRun fails when one of them did
		// not happen.
		{name: "check that each scene of interactive transactions and of idempotency keys happened in the completion run", group: groupCompletion, check: passed(harnessPackage, "TestCompletionRun")},
	},
	// Types. The tests send the values of every type through a server.
	7: {
		// CAST of each pair of types: a pair that has a rule converts as
		// the rule says, and a pair without one is TYPE_MISMATCH.
		{name: "check CAST for every pair of types", group: groupCheck, check: passed(conformancePackage,
			"TestCastOfEveryPairOfTypes",
			"TestCastOfAValueFollowsTheRuleOfItsPair",
		)},
		// The test vectors of each external standard, kept in testdata
		// with their sources, go through CAST on a server.
		{name: "check the types against the IANA Time Zone Database, RFC 3339, RFC 9562, RFC 8785, RFC 4648, and a public JSON test suite", group: groupCheck, check: passed(conformancePackage,
			"TestCastFollowsTheTimeZoneDatabase",
			"TestCastReadsTheTimestampsOfRFC3339",
			"TestCastReadsTheUUIDsOfRFC9562",
			"TestCastWritesFloat64InTheTextOfRFC8785",
			"TestCastWritesBytesInJSONInTheBase64OfRFC4648",
			"TestCastToJSONFollowsJSONTestSuite",
		)},
		// The values come from a generator: each scalar type with the edges
		// of its range, and Array, Map, and Struct in each other, with NULL
		// where the types allow it.
		{name: "check with generated values that a value reads back from its text and from Protobuf, and that the comparisons agree with the order of a primary key", group: groupCheck, check: passed(conformancePackage,
			"TestAValueOfEachTypeReadsBackFromItsText",
			"TestAValueOfEachTypeComesBackFromItsParameter",
			"TestTheComparisonsOfEachTypeAgreeWithTheOrderOfAPrimaryKey",
		)},
		// The load of the verification harness has a table with a column of
		// each type, and a table with a primary key of each type that can be
		// a key. The short run checks the replay of the committed entries of
		// each run. The checkers of the types report a value in another
		// form, a row out of the order of its ORDER BY, and a NULL where the
		// type has none.
		{name: "check the load of every type and the replay on a server, and that the checkers of the types report a violation", group: groupCheck, check: passed(harnessPackage,
			"TestShortRun",
			"TestTheChecksFindNoViolationInTheTypeScript",
			"TestTheModelWritesAParameterAsTheRulesOfTheTypesSay",
			"TestTheModelOrdersTheValuesAsTheRulesOfTheTypesSay",
			"TestCheckTransactionsReportsARowOutOfTheOrderOfOrderBy",
			"TestCheckTransactionsReportsAReadOfAValueInAnotherForm",
			"TestCheckTransactionsReportsAnEntryThatWritesAnotherDecimal",
			"TestCheckStateReportsANullInAFieldOfAStructThatDoesNotAllowNull",
		)},
		// The completion run sends the load of every type with the faults,
		// and checks the replay of each run.
		{name: "check that the completion run with the load of every type passed", group: groupCompletion, check: passed(harnessPackage, "TestCompletionRun")},
	},
	// Expressions and functions. The tests send the expressions through a
	// server.
	8: {
		// For each pair of operators, the expression without parentheses
		// has the outcome of the grouping that the precedence gives, and
		// the operands tell the two groupings apart.
		{name: "check the precedence of every pair of operators", group: groupCheck, check: passed(conformancePackage,
			"TestEachPairOfOperatorsFollowsThePrecedence",
			"TestThePrecedenceModelTellsTheGroupingsApart",
		)},
		// An expression that fails where the order of the evaluation
		// reaches it gives no error where the order does not evaluate it:
		// in CASE, COALESCE, AND, OR, a row that WHERE leaves out, and a
		// term of WHERE that narrows the range of the read.
		{name: "check the order of the evaluation with expressions that the order does not evaluate", group: groupCheck, check: passed(conformancePackage,
			"TestAnExpressionThatIsNotEvaluatedCausesNoError",
			"TestATermOfWhereFailsOnlyWhereTheOrderOfAndReachesIt",
		)},
		// lower and upper map each code point as the Unicode Character
		// Database in the testdata says. The arithmetic of DECIMAL agrees
		// with math/big, on a server and in the package of the decimals.
		{name: "check the expressions against the Unicode Character Database and an independent arbitrary-precision decimal implementation", group: groupCheck, check: func(r *testResults) error {
			return errors.Join(
				passed(conformancePackage, "TestLowerAndUpperFollowTheUnicodeData", "TestDecimalArithmeticAgreesWithMathBig")(r),
				passed(decimalPackage, "TestArithmeticAgreesWithMathBig", "TestArithmeticAtTheEdges", "TestDivmodAgreesWithMathBig", "TestMul128AgreesWithMathBig")(r),
			)
		}},
		// Concurrent transactions generate the values of uuidv7() while the
		// clock of the operating system goes back, and the values grow in
		// the order of their generation. The check of the order finds a
		// server whose values follow the clock back. After a restart with
		// the clock behind, each new value is greater than each committed
		// value.
		{name: "check that uuidv7() grows in the order of generation under concurrency, while the clock goes back, and across a restart", group: groupCheck, check: passed(conformancePackage,
			"TestUUIDv7GrowsInTheOrderOfGenerationWhileTheClockGoesBack",
			"TestTheCheckOfTheUUIDv7OrderFindsUUIDsThatGoBack",
			"TestUUIDv7AfterARestartIsGreaterThanEachCommittedValue",
		)},
		// The load of the verification harness reads and writes the
		// values of expressions and functions, with uuidv7() and NOW(). A
		// model of the rules of the expressions gives their outcomes. The
		// short run checks the replay of the committed entries of each
		// run. The checkers report a computed value or an error that no
		// state gives, a uuidv7() that does not grow or has another
		// version, and a NOW() that goes back or changes in one
		// transaction.
		{name: "check the load of expressions and functions and the replay on a server, and that the checkers of the expressions report a violation", group: groupCheck, check: passed(harnessPackage,
			"TestShortRun",
			"TestTheModelGivesWhatTheRulesOfTheExpressionsSay",
			"TestTheChecksFindNoViolationInTheExpressionScript",
			"TestCheckTransactionsReportsAReadOfAnotherComputedValue",
			"TestCheckTransactionsReportsAnEntryWithAnotherComputedValue",
			"TestCheckTransactionsReportsAnErrorThatNoStateGives",
			"TestCheckTransactionsReportsAUUIDv7ThatDoesNotGrow",
			"TestCheckTransactionsReportsAUUIDOfAnotherVersion",
			"TestCheckTransactionsReportsANowThatGoesBack",
			"TestCheckTransactionsReportsAnotherNowInOneTransaction",
		)},
		// The check of the verification harness itself: with a defect of
		// the test-only build that makes uuidv7() or NOW() go back, the
		// harness reports it under the load of the completion run.
		{name: "check that the verification harness reports a uuidv7() and a NOW() that go back", group: groupCheck, check: passed(harnessPackage,
			"TestRunFaultsReportsAUUIDv7ThatGoesBack",
			"TestRunFaultsReportsANowThatGoesBack",
		)},
		// The completion run sends the load of expressions and functions
		// with the faults, and checks the replay of each run.
		{name: "check that the completion run with the load of expressions and functions passed", group: groupCompletion, check: passed(harnessPackage, "TestCompletionRun")},
	},
	// Queries. The tests send generated queries through a server.
	9: {
		// Each form of SQL that the DB does not have fails with SQL_SYNTAX,
		// in a batch and with Query, and a batch with one commits nothing.
		{name: "check that the syntax the DB does not have fails", group: groupCheck, check: passed(conformancePackage, "TestSQLScopeSyntaxTheDBDoesNotHaveFails")},
		// A generator makes queries, and rewrites each into forms that
		// must give the same rows, such as the rows where a condition is
		// TRUE, FALSE, and NULL, put together. The rows of each form are
		// the rows of the query.
		{name: "check that the transformed forms of generated queries give the same rows", group: groupCheck, check: passed(conformancePackage, "TestTransformedFormsOfGeneratedQueriesGiveTheSameRows")},
		// A generator makes statements whose terms narrow the ranges of
		// their reads, and terms that do not. A write into a key that meets
		// the terms on the range columns that EXPLAIN shows conflicts with
		// the transaction of the statement, and a write into another key
		// does not.
		{name: "check that EXPLAIN agrees with the conflicts of generated statements", group: groupCheck, check: passed(conformancePackage,
			"TestExplainAgreesWithTheConflictsOfGeneratedStatements",
			"TestInAndIsNullNarrowTheRangesOfAConflict",
		)},
		// The load of the verification harness sends transactions with
		// subqueries, WITH, UNION, aggregates, INSERT ... SELECT, and
		// RETURNING. A model of the rules of the queries gives their rows.
		// The short run checks each run against its serial run, and the
		// replay of its committed entries. The checkers report a read or a
		// write of a query that no state gives, and a LIMIT without ORDER BY
		// with another number of rows than the serial run.
		{name: "check the load of queries and the serial check on a server, and that the checkers of the queries report a violation", group: groupCheck, check: passed(harnessPackage,
			"TestShortRun",
			"TestTheQueryScriptReturnsTheRowsOfTheRules",
			"TestTheChecksFindNoViolationInTheQueryScript",
			"TestTheChecksTakeAnyRowsOfALimitWithoutOrderBy",
			"TestCheckTransactionsReportsAReadOfTwoTablesWithRowsOfNoState",
			"TestCheckTransactionsReportsAReadWithoutItsRowOfNoMatch",
			"TestCheckTransactionsReportsQueriesOfABatchWithRowsOfNoState",
			"TestCheckTransactionsReportsALimitWithoutOrderByWithARowOfNoState",
			"TestCheckTransactionsReportsALimitWithOrderByWithAnotherRow",
			"TestCheckTransactionsReportsALimitWithOrderByOutOfItsOrder",
			"TestCheckTransactionsReportsAReadOfACommittedBatchWithOtherRows",
			"TestCheckTransactionsReportsOtherRowsOfReturning",
			"TestCheckTransactionsReportsAnInsertSelectThatWritesOtherRows",
			"TestCheckTransactionsReportsAnUpdateWhoseSubqueryFindsOtherRows",
			"TestCheckSerialReportsALimitWithoutOrderByWithAnotherNumberOfRows",
		)},
		// The check of the verification harness itself: with a defect of
		// the test-only build that records the reads of only the first table
		// of a statement, the harness reports TX-3 under the load of the
		// completion run.
		{name: "check that the verification harness reports a statement that records the reads of its first table only", group: groupCheck, check: passed(harnessPackage, "TestRunFaultsReportsAStatementThatRecordsItsFirstTableOnly")},
		// The completion run sends the load of queries with the faults, and
		// checks each run.
		{name: "check that the completion run with the load of queries passed", group: groupCompletion, check: passed(harnessPackage, "TestCompletionRun")},
	},
	// Tables. The steps of milestones 0 to 2 hold the conditions that every
	// milestone has: the runs of the tests run the conformance tests of the
	// tables, the output check reads their output, the replay check and the
	// completion run send the load of the tables, and the check of the
	// generated outputs holds the list of the system views.
	10: {
		// Two sets of tables have the same rows: one with indexes,
		// multi-valued indexes, unique constraints, and links, and one
		// with none of them. Generated writes change both, and generated
		// queries, with each condition that narrows a read, paths, and
		// ORDER BY with LIMIT, give the same rows on both. The reads
		// choose each kind of key.
		{name: "check that generated queries give the same rows on tables with indexes and on tables without them", group: groupCheck, check: passed(conformancePackage, "TestIndexesGiveTheRowsOfTablesWithoutThem")},
		// A read by a unique constraint or an index conflicts only with a
		// write into the ranges of its entries, and not with a write of a
		// row out of them. The generated statements read by indexes too,
		// and a write out of the ranges that EXPLAIN shows does not
		// conflict. IN (<query>) narrows a read as an equality does.
		{name: "check that a read narrowed by an index does not conflict with a write out of its ranges", group: groupCheck, check: passed(conformancePackage,
			"TestAReadByAnIndexConflictsOnlyWithAWriteIntoItsRanges",
			"TestExplainAgreesWithTheConflictsOfGeneratedStatements",
			"TestInAQueryNarrowsARead",
		)},
		// Concurrent inserts take different numbers. A number that a
		// transaction showed is never given again: after a rollback, after
		// a batch that runs again, after a PURGE TENANT that commits after
		// the snapshot of the insert, and after the server stops without
		// warning and starts again.
		{name: "check that AUTO_INCREMENT gives no number twice under concurrent inserts, and after an abort and a restart", group: groupCheck, check: func(r *testResults) error {
			return errors.Join(
				passed(conformancePackage,
					"TestConcurrentInsertsTakeDifferentNumbers",
					"TestNoNumberIsGivenAgainAfterTheServerStops",
				)(r),
				passed(txnPackage,
					"TestConcurrentInsertsTakeDifferentNumbersAndNoNumberIsGivenAgain",
					"TestABatchThatRunsAgainTakesNewNumbers",
					"TestANewTermGivesNoNumberOfTheTermBefore",
					"TestATransactionThatTakesANumberAfterAPurgeOfTheCounterConflicts",
					"TestABatchThatTakesANumberAfterAPurgeOfTheCounterRunsAgain",
				)(r),
			)
		}},
		// The load of the verification harness writes tables with unique
		// constraints, CHECK constraints, generated columns, AUTO_INCREMENT
		// keys of each tenant, indexes, and links, and reads them with
		// paths, ARRAY(<query>), and IN (<query>). A model of the rules of
		// the tables gives the writes, the rows, and the errors of the
		// rules. The state check holds TX-5 for the unique constraints, the
		// CHECK constraints, the links, and the entries of the indexes. The
		// short run checks each run against its serial run, and the replay
		// of its committed entries. Each checker of the rules gets a
		// history or a state with a violation, and reports it.
		{name: "check TX-5 of the unique constraints, the CHECK constraints, the links, and the indexes, and the load of the rules of the tables on a server", group: groupCheck, check: passed(harnessPackage,
			"TestShortRun",
			"TestTheRuleScriptReturnsTheRowsOfTheRules",
			"TestTheChecksFindNoViolationInTheRuleScript",
			"TestCheckStateReportsTwoRowsWithTheValuesOfAUniqueConstraint",
			"TestCheckStateReportsARowThatBreaksACheckConstraint",
			"TestCheckStateReportsALinkToNoRow",
			"TestCheckStateReportsAMissingEntryAndAnEntryOfNoRow",
			"TestCheckTransactionsReportsAnErrorOfARuleThatNoStateGives",
			"TestCheckTransactionsReportsAPathAndChildrenOfAnotherTenant",
			"TestCheckTransactionsReportsAGeneratedColumnOfAnotherValue",
			"TestCheckTransactionsReportsTheEntriesOfAnIndexThatNoStatementWrites",
			"TestCheckTransactionsReportsACounterThatNoStatementTakes",
			"TestCheckNumbersReportsANumberThatACounterGivesTwice",
			"TestCountRuleScenesCountsTheScenesOfTheHistory",
		)},
		// The check of the verification harness itself: with a defect of
		// the test-only build that keeps the entry of the old values of a
		// row that an UPDATE changes, the harness reports TX-5 under the
		// load of the completion run.
		{name: "check that the verification harness reports an entry of an index that an UPDATE keeps", group: groupCheck, check: passed(harnessPackage, "TestRunFaultsReportsAnEntryThatAnUpdateKeeps")},
		// The completion run sends the load of the rules of the tables with
		// the faults, checks each run, and fails when a scene of the rules
		// of the tables did not happen.
		{name: "check that the completion run with the load of the rules of the tables passed", group: groupCompletion, check: passed(harnessPackage, "TestCompletionRun")},
	},
}

// purgeCostLine starts the line of the output of TestCompletionRun with the
// cost of the range deletions of PURGE TENANT.
const purgeCostLine = "the cost of the range deletions of PURGE TENANT: "

// configurations are the names of the configurations that each conformance
// scenario runs on: a server with --in-memory, and a single node that writes
// to disk.
var configurations = []string{"in-memory", "single-node"}

// oneConfiguration are the conformance tests whose scenario runs on one of
// configurations, each with the reason.
var oneConfiguration = []oneConfigurationTest{
	{conformancePackage, "TestABatchAtTheLimitOfTheWritesMakesACheckpoint", "a server with --in-memory makes no checkpoint"},
	{conformancePackage, "TestARequestInProgressEndsWithItsConnectionWhenTheServerStopsItself", "the server stops itself when it cannot write its checkpoint, which a server with --in-memory does not write"},
	{conformancePackage, "TestStopWaitAnswersCommitResultUnknownToACommitAtTheLimit", "with --in-memory, the Log Layer commits each entry when it takes it, so no commit waits for it"},
	{conformancePackage, "TestUUIDv7AfterARestartIsGreaterThanEachCommittedValue", "a server with --in-memory keeps no committed value across a restart"},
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
const usage = "usage: go run ./tools/milestone [-group <group>] [-results <directory>] <number>"

func run(args []string) (err error) {
	flags := flag.NewFlagSet("milestone", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	groupName := flags.String("group", "", "")
	results := flags.String("results", "", "")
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
	r := &runner{steps: steps, results: *results, scratch: scratch, clean: requireCleanTree, stdout: os.Stdout, stderr: os.Stderr, getenv: os.Getenv}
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
	// clean returns an error when the working tree is not clean. when says
	// at which point of the run, for the message.
	clean func(when string) error
	// stdout and stderr get the output of the commands of the steps. stderr
	// also gets the name of each step, and each warning.
	stdout, stderr io.Writer
	// getenv returns the value of a variable of the environment. The
	// variables of GitHub Actions say in which form a warning goes out.
	getenv func(string) string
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
			if err := os.Remove(r.resultsFile(tg)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return 0, fmt.Errorf("remove the results of an earlier run: %w", err)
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

// gather writes the results of every run of the tests to one file, in the
// order of the runs in the steps, and returns its path. It leaves out a run
// that has no results in the directory of the results. It fails when no run
// has results.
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

// runStep runs the step s of milestone m.
func (r *runner) runStep(m int, s step) error {
	if _, err := fmt.Fprintf(r.stderr, "milestone %d: %s\n", m, s.name); err != nil {
		return err
	}
	if s.check != nil {
		gathered, err := r.gather()
		if err != nil {
			return fmt.Errorf("milestone %d condition %q: %w", m, s.name, err)
		}
		res, err := readTestResults(gathered)
		if err != nil {
			return fmt.Errorf("milestone %d condition %q: %w", m, s.name, err)
		}
		// The warnings go out before the check, so that a check that fails
		// does not hide them.
		if s.warn != nil {
			for _, message := range s.warn(res) {
				if err := r.warn(message); err != nil {
					return fmt.Errorf("milestone %d condition %q: %w", m, s.name, err)
				}
			}
		}
		if s.show != nil {
			for _, line := range s.show(res) {
				if err := r.note(line); err != nil {
					return fmt.Errorf("milestone %d condition %q: %w", m, s.name, err)
				}
			}
		}
		if err := s.check(res); err != nil {
			return fmt.Errorf("milestone %d condition %q failed: %w", m, s.name, err)
		}
		return nil
	}
	argv := s.argv
	if s.tests != nil {
		argv = s.tests.argv()
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout = r.stdout
	cmd.Stderr = r.stderr
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var f *os.File
	if s.tests != nil {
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
			return fmt.Errorf("milestone %d condition %q failed: %w%s", m, s.name, err, failedTests(r.resultsFile(s.group), *s.tests))
		}
		return fmt.Errorf("milestone %d condition %q failed: %w", m, s.name, err)
	}
	return nil
}

// warn tells a person what does not fail the run. It writes message as a line
// to stderr.
//
// In a job of GitHub Actions, where GITHUB_ACTIONS is "true", the line is the
// workflow command of a warning. GitHub shows it as an annotation of the job.
// When GITHUB_STEP_SUMMARY names the file of the job summary, warn also adds
// a line with message to that file.
func (r *runner) warn(message string) error {
	line := "milestone: warning: " + message
	if r.getenv("GITHUB_ACTIONS") == "true" {
		line = "::warning::" + commandData(message)
	}
	if _, err := fmt.Fprintln(r.stderr, line); err != nil {
		return err
	}
	return r.summarize("the warning", "- warning: "+markdownText(message))
}

// note tells a person a measure of a step. It writes line to stderr, and
// adds it to the job summary when GITHUB_STEP_SUMMARY names its file.
func (r *runner) note(line string) error {
	if _, err := fmt.Fprintln(r.stderr, "milestone: "+line); err != nil {
		return err
	}
	return r.summarize("the measure", "- "+markdownText(line))
}

// summarize adds line to the job summary of GitHub Actions, when
// GITHUB_STEP_SUMMARY names its file. what names the line in an error.
func (r *runner) summarize(what, line string) (err error) {
	summary := r.getenv("GITHUB_STEP_SUMMARY")
	if summary == "" {
		return nil
	}
	f, err := os.OpenFile(summary, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("add %s to the job summary: %w", what, err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("add %s to the job summary: %w", what, cerr))
		}
	}()
	if _, err := fmt.Fprintln(f, line); err != nil {
		return fmt.Errorf("add %s to the job summary: %w", what, err)
	}
	return nil
}

// commandData returns s as the data of a workflow command of GitHub Actions.
// The data is one line, and "%" starts an escape in it.
func commandData(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}

// markdownText returns the Markdown that shows s as it is, on one line. A
// backslash before a punctuation character of ASCII takes the meaning that
// the character has in Markdown away.
func markdownText(s string) string {
	var b strings.Builder
	for _, c := range s {
		switch {
		case c == '\n' || c == '\r':
			c = ' '
		case strings.ContainsRune("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", c):
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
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
// The boundary tests have a subtest for each Journal.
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

// lines returns a function that gives the lines of the output of the test
// name of the package pkg that start with prefix, with no prefix and no
// space at their ends. A line of t.Log starts with the file and the line of
// the call, which it leaves out.
func lines(pkg, name, prefix string) func(*testResults) []string {
	return func(r *testResults) []string {
		var out []string
		for _, line := range r.output[testID{pkg: pkg, name: name}] {
			if _, rest, ok := strings.Cut(line, prefix); ok {
				out = append(out, strings.TrimSpace(rest))
			}
		}
		return out
	}
}

// hasLine returns a check that passes when the output of the test name of
// the package pkg has a line with prefix.
func hasLine(pkg, name, prefix string) func(*testResults) error {
	return func(r *testResults) error {
		if len(lines(pkg, name, prefix)(r)) == 0 {
			return fmt.Errorf("the output of the test %s has no line with %q", testID{pkg: pkg, name: name}, prefix)
		}
		return nil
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

// oneConfigurationTest is a conformance test whose scenario runs on one
// configuration, with the reason.
type oneConfigurationTest struct {
	pkg, name string
	reason    string
}

// ranOnEachConfiguration returns a check that passes when each scenario of
// the package pkg that passed on one of configs also passed on each other
// one of them. A scenario runs once for each combination of the values of the axes
// of the conformance tests, in a subtest whose name has the value of each
// axis, joined by ",", such as "grpc,in-memory". The subtests of one parent
// are one scenario. The check leaves out the scenarios of the tests of only.
// A test of only that the results do not have fails the check, so that the
// list holds no name of a test that is gone.
func ranOnEachConfiguration(pkg string, configs []string, only []oneConfigurationTest) func(*testResults) error {
	return func(r *testResults) error {
		skip := map[string]bool{}
		var errs []error
		for _, o := range only {
			skip[o.name] = true
			if _, ok := r.outcome[testID{pkg: o.pkg, name: o.name}]; !ok {
				errs = append(errs, fmt.Errorf("the list of the scenarios on one configuration names %s, and the results have no such test; remove it from oneConfiguration, or give it the new name of the test", testID{pkg: o.pkg, name: o.name}))
			}
		}
		// ran holds, for each scenario, the configurations that it passed on.
		ran := map[string]map[string]bool{}
		for id := range r.outcome {
			parent, sub, ok := cutLast(id.name, "/")
			if id.pkg != pkg || !ok || r.outcome[id] != "pass" {
				continue
			}
			top, _, _ := strings.Cut(id.name, "/")
			if skip[top] {
				continue
			}
			for _, value := range strings.Split(sub, ",") {
				if slices.Contains(configs, value) {
					if ran[parent] == nil {
						ran[parent] = map[string]bool{}
					}
					ran[parent][value] = true
				}
			}
		}
		for _, scenario := range slices.Sorted(maps.Keys(ran)) {
			var missing []string
			for _, c := range configs {
				if !ran[scenario][c] {
					missing = append(missing, c)
				}
			}
			if len(missing) > 0 {
				errs = append(errs, fmt.Errorf("the scenario %s passed on %v and not on %v; declare each configuration in the scenario, or add the test to oneConfiguration of tools/milestone with the reason", testID{pkg: pkg, name: scenario}, slices.Sorted(maps.Keys(ran[scenario])), missing))
			}
		}
		return errors.Join(errs...)
	}
}

// The send modes of the conformance tests, by their values in the names of
// the subtests.
const (
	sendBatch       = "batch"
	sendInteractive = "interactive"
)

// batchEntryPoints are the entry points of the conformance tests that send
// each transaction as a batch: HTTP/JSON has no bidirectional stream, so it
// cannot send an interactive transaction.
var batchEntryPoints = []string{"http-json"}

// batchOnlyLine starts the line of the output of a combination in the
// interactive mode that the runner of the conformance tests skips, because
// its scenario runs only with batches. The reason follows it.
const batchOnlyLine = "the scenario runs only in the send modes [batch]: "

// interactiveRuns returns, for each scenario of the package pkg that passed a
// combination with batches on an entry point that is not in batchOnly, the
// outcome of the same combination with interactive transactions: "pass", a
// skip with the reason of a scenario that runs only with batches, or an
// error. A scenario runs once for each combination of the values of the axes
// of the conformance tests, in a subtest whose name has the value of each
// axis, joined by ",", such as "grpc,in-memory,batch". The subtests of one
// parent are one scenario.
func interactiveRuns(r *testResults, pkg string, batchOnly []string) (ran map[string]bool, reasons map[string]string, errs []error) {
	ran, reasons = map[string]bool{}, map[string]string{}
	for id, outcome := range r.outcome {
		parent, sub, ok := cutLast(id.name, "/")
		if id.pkg != pkg || !ok || outcome != "pass" {
			continue
		}
		values := strings.Split(sub, ",")
		i := slices.Index(values, sendBatch)
		if i < 0 || slices.ContainsFunc(values, func(v string) bool { return slices.Contains(batchOnly, v) }) {
			continue
		}
		values[i] = sendInteractive
		other := testID{pkg: pkg, name: parent + "/" + strings.Join(values, ",")}
		switch r.outcome[other] {
		case "pass":
			ran[parent] = true
			continue
		case "skip":
			for _, reason := range lines(pkg, other.name, batchOnlyLine)(r) {
				if reason != "" {
					reasons[parent] = reason
				}
			}
			if reasons[parent] != "" {
				continue
			}
		}
		errs = append(errs, fmt.Errorf("the test %s passed, and %s did not pass, and was not skipped with the reason of a scenario that runs only with batches; declare eachSendMode in the scenario, or batchOnly with the reason", id, other))
	}
	return ran, reasons, errs
}

// ranInEachSendMode returns a check that passes when each combination of a
// scenario of the package pkg that passed with batches also passed with
// interactive transactions, or was skipped because its scenario runs only
// with batches, with the reason. It leaves out the entry points of
// batchOnly. The runner fails a scenario when two of its combinations that
// differ only in the send mode give different outcomes, so a scenario that
// passed in both modes gave the same result in both.
func ranInEachSendMode(pkg string, batchOnly []string) func(*testResults) error {
	return func(r *testResults) error {
		ran, _, errs := interactiveRuns(r, pkg, batchOnly)
		if len(ran) == 0 && len(errs) == 0 {
			errs = append(errs, fmt.Errorf("no scenario of %s passed with interactive transactions", pkg))
		}
		slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
		return errors.Join(errs...)
	}
}

// sendModeCounts returns a function that gives a line with the number of the
// scenarios of the package pkg that passed with batches and with
// interactive transactions, and the number of those that ran only with
// batches, as ranInEachSendMode finds them.
func sendModeCounts(pkg string, batchOnly []string) func(*testResults) []string {
	return func(r *testResults) []string {
		ran, reasons, _ := interactiveRuns(r, pkg, batchOnly)
		only := 0
		for scenario := range reasons {
			if !ran[scenario] {
				only++
			}
		}
		return []string{fmt.Sprintf("the conformance scenarios that send transactions: %d ran with batches and with interactive transactions, and %d ran only with batches, each with a reason", len(ran), only)}
	}
}

// cutLast slices s around the last instance of sep.
func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

// slowTest is a test that can take more than the limit of the time of a
// test, with the reason.
type slowTest struct {
	pkg, name string
	reason    string
}

// resultsHave returns a check that passes when the results have each test of
// slow. So the list of the slow tests holds no name of a test that is gone.
func resultsHave(slow []slowTest) func(*testResults) error {
	return func(r *testResults) error {
		var errs []error
		for _, s := range slow {
			id := testID{pkg: s.pkg, name: s.name}
			if _, ok := r.outcome[id]; !ok {
				errs = append(errs, fmt.Errorf("the list of the slow tests names %s, and the results have no such test; remove it from slowTests, or give it the new name of the test", id))
			}
		}
		return errors.Join(errs...)
	}
}

// tooSlow returns the warnings of a step: one for each test that took more
// than limit seconds, other than the tests of slow and their subtests. So a
// person learns that a test is slow, and the reason of a slow test is in the
// list.
//
// The time of a test with subtests that run one after the other has their
// times. So a test and its subtests give one warning, with the part that
// took the longest.
func tooSlow(limit float64, slow []slowTest) func(*testResults) []string {
	return func(r *testResults) []string {
		listed := map[testID]bool{}
		for _, s := range slow {
			listed[testID{pkg: s.pkg, name: s.name}] = true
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
		var warnings []string
		for _, test := range tests {
			part := slowest[test]
			warnings = append(warnings, fmt.Sprintf("the test %s took %.1f s, and the limit of a test that is not in the list of the slow tests is %g s; if most runs are over the limit, make the test faster, or add %s to slowTests of tools/milestone with the reason", part, r.seconds[part], limit, test))
		}
		return warnings
	}
}

// failedTests returns the output of the tests and of the packages that
// failed in the file of the results of the run at path, for the message of
// the error. After the output of a package with the seed of the order of its
// tests, a line gives the command that runs them again in that order. It
// returns "" when it cannot read the file.
func failedTests(path string, run tests) string {
	r, err := readTestResults(path)
	if err != nil {
		return ""
	}
	var failed []testID
	for id, outcome := range r.outcome {
		if outcome == "fail" {
			failed = append(failed, id)
		}
	}
	slices.SortFunc(failed, func(a, b testID) int { return strings.Compare(a.String(), b.String()) })
	var b strings.Builder
	for _, id := range failed {
		fmt.Fprintf(&b, "\n--- FAIL: %s\n%s", id, strings.Join(r.output[id], ""))
		if seed := shuffleSeed(r.output[id]); id.name == "" && seed != "" {
			fmt.Fprintf(&b, "to run the tests of %s again in the same order: %s\n", id.pkg, run.repeat(id.pkg, seed))
		}
	}
	return b.String()
}

// shuffleSeed returns the seed of the order of the tests in output, the output
// of a package. The test binary writes the seed on a line of its own when
// -shuffle is on. shuffleSeed returns "" when output has no such line.
func shuffleSeed(output []string) string {
	for _, line := range output {
		if seed, ok := strings.CutPrefix(strings.TrimSpace(line), "-test.shuffle "); ok {
			return seed
		}
	}
	return ""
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
