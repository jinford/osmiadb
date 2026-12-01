//go:build !osmiatest

package memtable

// linkLoaded does nothing in the release build. In the test-only build, it
// runs a hook after a seek loads a link.
func linkLoaded() {}
