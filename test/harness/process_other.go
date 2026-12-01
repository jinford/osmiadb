//go:build !linux

package harness

import "os/exec"

// endWithTestBinary does nothing on this operating system, which gives the
// harness no signal for the end of the test binary. A test binary that ends
// while a life runs can leave the child process of the life.
func endWithTestBinary(*exec.Cmd) {}

// serverHost returns the address on which the next server process listens.
// On this operating system, the loopback interface can hold only
// 127.0.0.1.
func serverHost() string { return "127.0.0.1" }
