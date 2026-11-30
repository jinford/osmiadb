//go:build unix

package harness

import (
	"os"
	"syscall"
)

// sigkill sends SIGKILL to the process. It makes no other process: a copy of
// the process would hold the locks of its open files until the copy ends.
func sigkill() error { return syscall.Kill(os.Getpid(), syscall.SIGKILL) }
