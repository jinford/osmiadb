package main

import (
	"os"
	"strconv"
	"syscall"
	"testing"

	"github.com/osmiadb/osmia/internal/testkit/leakcheck"
)

// fakeGoEnv names the environment variable that makes the test binary act as
// the go command for TestSystemGoTest. Its value is the exit code, or "kill"
// for a process that a signal ends.
const fakeGoEnv = "STRESS_FAKE_GO"

func TestMain(m *testing.M) {
	if v := os.Getenv(fakeGoEnv); v != "" {
		if v == "kill" {
			if err := syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
				os.Exit(100)
			}
		}
		code, err := strconv.Atoi(v)
		if err != nil {
			os.Exit(100)
		}
		os.Exit(code)
	}
	os.Exit(leakcheck.Run(m))
}
