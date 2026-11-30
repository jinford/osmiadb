//go:build !linux

package conformance

import "os/exec"

// endsWithTestBinary says that a process of the process helper ends when the
// test binary ends. This operating system gives the helper no way to make it
// so: a test binary that ends without its cleanups leaves its processes.
const endsWithTestBinary = false

// endWithTestBinary does nothing on this operating system.
func endWithTestBinary(*exec.Cmd) {}
