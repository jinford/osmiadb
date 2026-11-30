//go:build !osmiatest

package harness_test

import (
	"testing"

	"github.com/jinford/osmiadb/test/harness"
)

// TestRunFaultsRefusesTheFaultsOfTheTestOnlyBuild checks that this build
// refuses the crash points and the write failures, which need the disk of
// the test-only build, before it runs anything.
func TestRunFaultsRefusesTheFaultsOfTheTestOnlyBuild(t *testing.T) {
	for _, size := range []harness.Size{{CrashPoints: 1}, {WriteFailures: 1}} {
		root := t.TempDir()
		if rep, err := harness.RunFaults(t.Context(), harness.FaultConfig{Seed: 1, Root: root, Size: size}); err == nil {
			t.Fatalf("RunFaults(%+v) = %+v, want an error", size, rep)
		}
		emptyDir(t, root)
	}
}
