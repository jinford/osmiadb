//go:build !osmiatest

package engine

// moveHook does nothing in the release build. In the test-only build, it
// runs the hook of a test at a point of the move of a pinned memtable.
func moveHook(movePoint) {}

// The release build has no deliberate defect of the move. The test-only
// build has variables in their place.
const (
	splitMove = false
	noMove    = false
)
