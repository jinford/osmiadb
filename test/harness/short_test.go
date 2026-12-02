package harness_test

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/osmiadb/osmia/test/harness"
)

var seedFlag = flag.String("seed", "", "the seed, in decimal: the short run runs only this seed instead of the fixed seeds and one new seed, and the completion run and the runs with a defect switch run it instead of a new seed")

// keepEnv names the environment variable that holds the directory for the
// runs that find a violation. Without it, the runs go to the directory
// osmia-harness in the temporary directory of the operating system.
const keepEnv = "OSMIA_HARNESS_KEEP"

// logLayers are the Log Layers that the short run runs on.
var logLayers = []harness.LogLayer{harness.Mem}

// keepRoot returns the directory for the runs that find a violation. It is
// not a directory of the test, because the test removes those at its end.
func keepRoot() string {
	if dir := os.Getenv(keepEnv); dir != "" {
		return dir
	}
	return filepath.Join(os.TempDir(), "osmia-harness")
}

// shortRunSeeds returns the seeds of the short run: the fixed seeds and one
// new seed, or only the seed of the flag -seed.
func shortRunSeeds(t *testing.T) []harness.Seed {
	if *seedFlag != "" {
		s, err := harness.ParseSeed(*seedFlag)
		if err != nil {
			t.Fatal(err)
		}
		return []harness.Seed{s}
	}
	s := harness.NewSeed()
	t.Logf("the new seed is %s; run it again with: go test ./test/harness -run TestShortRun -seed=%s", s, s)
	return append(harness.FixedSeeds(), s)
}

// TestShortRun is the short run: the load of every fixed seed and of one new
// seed, on every Log Layer and on a server through its public entries, and
// the faults of the short size with each of these seeds. It passes when the
// checkers find no violation, when the run injects each fault of the size,
// and when each scene of the faults of the size happens.
func TestShortRun(t *testing.T) {
	seeds := shortRunSeeds(t)
	total := harness.Scenes{}
	for _, ll := range logLayers {
		for _, seed := range seeds {
			t.Run(ll.Name+"/seed="+seed.String(), func(t *testing.T) {
				res, err := harness.Run(t.Context(), harness.Config{Seed: seed, LogLayer: ll, Root: keepRoot()})
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%d events, %d commits, state at %s, scenes %v", len(res.History), len(res.Commits), res.Live, res.Scenes)
				total.Add(res.Scenes)
				reportViolations(t, res)
			})
		}
	}
	for _, seed := range seeds {
		t.Run(harness.ServerLogLayer+"/seed="+seed.String(), func(t *testing.T) {
			res, err := harness.RunServer(t.Context(), harness.ServerConfig{Seed: seed, Root: keepRoot()})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%d events, %d commits, state at %s, scenes %v", len(res.History), len(res.Commits), res.Live, res.Scenes)
			reportViolations(t, res)
			// A run on a server checks the batches against a serial run, the
			// reads against the earlier commits, and the rules of the
			// committed state.
			if !t.Failed() {
				for _, inv := range []string{"TX-3", "TX-4", "TX-5"} {
					t.Log("covers invariant " + inv)
				}
			}
		})
	}
	size := harness.ShortSize()
	faults := harness.Scenes{}
	injected := map[string]int{}
	for _, seed := range seeds {
		t.Run("faults/seed="+seed.String(), func(t *testing.T) {
			rep := runFaults(t, seed, size)
			faults.Add(rep.Scenes)
			for name, n := range rep.Injected {
				injected[name] += n
			}
			// The faults run the checks of the storage engine of the Table /
			// State layer: the layer that a start opens after a crash, the
			// views of the lives in child processes, the checks of the
			// test-only build at each step, the changed bit of a data file,
			// and the writes after a failed write.
			if !t.Failed() {
				for _, inv := range []string{"SE-1", "SE-2", "SE-3", "SE-4", "SE-5", "SE-6", "SE-7", "SE-10", "SE-11"} {
					t.Log("covers invariant " + inv)
				}
			}
		})
	}
	t.Logf("scenes of the short run: %v", total)
	t.Logf("scenes of the faults of the short run, with the size %+v: %v", size, faults)
	t.Logf("faults that the short run injected: %v", injected)
	checkFaults(t, size, len(seeds), injected, faults)
}

// reportViolations fails the test on each violation that the run res found.
func reportViolations(t *testing.T, res *harness.Result) {
	t.Helper()
	if len(res.Violations) == 0 {
		return
	}
	for _, v := range res.Violations {
		t.Error(v)
	}
	t.Errorf("the run of the seed %s found %d violations, and is kept in %s; after the fix, add the seed to the fixed seeds", res.Seed, len(res.Violations), res.Kept)
}

// runFaults runs the faults of size with the seed, and fails the test on
// each violation.
func runFaults(t *testing.T, seed harness.Seed, size harness.Size) *harness.FaultReport {
	t.Helper()
	rep, err := harness.RunFaults(t.Context(), harness.FaultConfig{Seed: seed, Root: keepRoot(), Size: size})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d runs, faults %v, scenes %v", rep.Runs, rep.Injected, rep.Scenes)
	for _, res := range rep.Failed {
		for _, v := range res.Violations {
			t.Errorf("%s: %v", res.Fault, v)
		}
		t.Errorf("the run of the %s found %d violations, and is kept in %s; after the fix, add the seed %s of the run of the faults to the fixed seeds", res.Fault, len(res.Violations), res.Kept, seed)
	}
	return rep
}

// checkFaults fails the test unless the runs of the faults of size with n
// seeds injected each fault of the size n times, and unless each scene of
// the faults of the size happened.
func checkFaults(t *testing.T, size harness.Size, n int, injected map[string]int, scenes harness.Scenes) {
	t.Helper()
	want := map[string]int{
		harness.FaultKill:       size.Kills,
		harness.FaultCrashPoint: size.CrashPoints,
		harness.FaultWrite:      size.WriteFailures,
		harness.FaultCorruption: size.Corruptions,
		harness.FaultClock:      size.ClockJumps,
	}
	for _, name := range harness.FaultNames {
		if got := injected[name]; got < want[name]*n {
			t.Errorf("the runs of the faults injected the fault %s %d times, want at least %d", name, got, want[name]*n)
		}
	}
	if missing := scenes.Missing(size.Scenes()); len(missing) > 0 {
		t.Errorf("the scenes %v of the faults did not happen", missing)
	}
}
