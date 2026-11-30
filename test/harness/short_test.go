package harness_test

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/jinford/osmiadb/test/harness"
)

var seedFlag = flag.String("seed", "", "run the short run with only this seed, in decimal, instead of the fixed seeds and one new seed")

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
// seed, on every Log Layer. It passes when the checkers find no violation.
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
				if len(res.Violations) == 0 {
					return
				}
				for _, v := range res.Violations {
					t.Error(v)
				}
				t.Errorf("the run of the seed %s found %d violations, and is kept in %s; after the fix, add the seed to the fixed seeds", seed, len(res.Violations), res.Kept)
			})
		}
	}
	t.Logf("scenes of the short run: %v", total)
}
