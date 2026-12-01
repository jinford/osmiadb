//go:build !osmiatest

package manifest

// syncSkips drops no sync. The test-only build has deliberate defects in its
// place.
type syncSkips struct{}

// skip reports that no defect drops the sync at the point.
func (syncSkips) skip(syncPoint) bool { return false }
