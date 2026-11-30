//go:build !osmiatest

package testport

// Enabled reports whether this build has the ports. It is false in the
// release build.
const Enabled = false

// Start does nothing in the release build. It ignores ControlEnv.
func Start() error { return nil }

// Fault reports false in the release build.
func Fault(FaultKind, string) bool { return false }

// Stall does nothing in the release build.
func Stall(FaultKind, string) {}

// Scene does nothing in the release build.
func Scene(string) {}

// Defect reports false in the release build.
func Defect(string) bool { return false }

// SetDefect does nothing in the release build.
func SetDefect(string, bool) {}
