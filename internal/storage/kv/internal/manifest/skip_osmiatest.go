//go:build osmiatest

package manifest

// syncSkips holds the deliberate defects of the tests: each one drops one
// sync of the switch or of the open, so that a test shows that its check
// finds the loss that the sync prevents. Only the test-only build has them.
type syncSkips struct {
	points map[syncPoint]bool
}

// skip reports whether the defect drops the sync at the point.
func (s syncSkips) skip(p syncPoint) bool { return s.points[p] }
