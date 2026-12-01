//go:build linux

package harness

import (
	"fmt"
	"os"
	"os/exec"
	"sync/atomic"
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

// serverHosts counts the server processes that the test binary started.
var serverHosts atomic.Uint32

// serverHost returns the address on which the next server process listens.
// Each server process of the test binary listens on its own address of
// 127.0.0.0/8, which the loopback interface of Linux holds whole. So a
// request of a run whose server process ended cannot reach the server of
// another run, which can take the same port. The first part of the address
// comes from the process ID, so that two test binaries that run at the same
// time use other addresses. It is never 255, so the address is never the
// broadcast address 127.255.255.255.
func serverHost() string {
	n := serverHosts.Add(1)
	return fmt.Sprintf("127.%d.%d.%d", 1+os.Getpid()%254, n>>8&0xff, n&0xff)
}
