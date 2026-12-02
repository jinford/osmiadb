//go:build osmiatest

package harness_test

import (
	"path/filepath"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/journal"
	"github.com/osmiadb/osmia/internal/journal/wal"
	"github.com/osmiadb/osmia/internal/testkit/testport"
	"github.com/osmiadb/osmia/test/harness"
)

// walLayer is the WAL Journal, in the directory wal of the data directory.
// It opens the WAL with the zero Options, so the WAL takes the segment size
// of the build.
var walLayer = harness.LogLayer{
	Name: "wal",
	Open: func(disk vfs.FS, dir string) (journal.Log, error) {
		return wal.Open(disk, filepath.Join(dir, "wal"), wal.Options{})
	},
	Reopen: func(l journal.Log, disk vfs.FS, dir string) (journal.Log, error) {
		if err := l.Close(); err != nil {
			return nil, err
		}
		return wal.Open(disk, filepath.Join(dir, "wal"), wal.Options{})
	},
}

// thresholdScenes are the scenes of the paths that the internal sizes start.
var thresholdScenes = []string{"wal_segment_started", "stream_segment_started", "memtable_flushed", "checkpoint_written"}

// TestSmallThresholdsReachEachPath runs the load of the fixed seeds on the
// WAL with the small thresholds of the test-only build. The run passes when
// the checkers find no violation, and when the scene of each path that a size
// starts happened: the change of a WAL segment, the change of a segment of a
// stream, the flush of a full memtable, and a checkpoint.
func TestSmallThresholdsReachEachPath(t *testing.T) {
	testport.SetSmallThresholds(true)
	t.Cleanup(func() { testport.SetSmallThresholds(false) })
	before := map[string]uint64{}
	for _, name := range thresholdScenes {
		before[name] = testport.SceneCount(name)
	}
	for _, seed := range harness.FixedSeeds() {
		res, err := harness.Run(t.Context(), harness.Config{Seed: seed, LogLayer: walLayer, Root: keepRoot()})
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range res.Violations {
			t.Error(v)
		}
		if len(res.Violations) > 0 {
			t.Errorf("the run of the seed %s with the small thresholds found %d violations, and is kept in %s", seed, len(res.Violations), res.Kept)
		}
	}
	for _, name := range thresholdScenes {
		n := testport.SceneCount(name) - before[name]
		t.Logf("the scene %s happened %d times", name, n)
		if n == 0 {
			t.Errorf("the scene %s did not happen in the run with the small thresholds", name)
		}
	}
}
