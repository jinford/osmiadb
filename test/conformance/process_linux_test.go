//go:build linux

package conformance

import (
	"os/exec"
	"syscall"
)

// endsWithTestBinary says that a process of the process helper ends when the
// test binary ends.
const endsWithTestBinary = true

// endWithTestBinary makes the kernel kill the process of cmd when the thread
// that starts it ends. A test binary that ends at its time limit, or that a
// signal kills, runs no cleanup. So the helper cannot kill its processes
// then, and without this they run on.
func endWithTestBinary(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
