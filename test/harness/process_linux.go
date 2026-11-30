//go:build linux

package harness

import (
	"os/exec"
	"syscall"
)

// endWithTestBinary makes the kernel kill the child process of cmd when the
// thread that starts it ends. A test binary that ends at its time limit, or
// that a signal kills, does not end its child processes itself. Without the
// kill of the kernel, the child process of a life that hangs, or of a life
// that waits for a kill at a time, runs on after the test binary.
func endWithTestBinary(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
