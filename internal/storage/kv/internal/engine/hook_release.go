//go:build !osmiatest

package engine

// hook does nothing in the release build. In the test-only build, it runs
// the hook of a test at a point of the switch of a flush.
func hook(swapPoint) {}

// The release build has no deliberate defect. The test-only build has
// variables in their place.
const (
	splitSwap       = false
	dropDeleteMarks = false
)
