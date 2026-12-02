//go:build !osmiatest

package engine

import "testing"

// quickChecks does nothing in the release build, which has no checks after
// each step. In the test-only build, it turns off the checks that read each
// key of the state.
func quickChecks(*testing.T) {}
