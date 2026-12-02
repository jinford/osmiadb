package harness_test

import (
	"os"
	"testing"

	"github.com/osmiadb/osmia/internal/testkit/leakcheck"
	"github.com/osmiadb/osmia/test/harness"
)

// TestMain runs one life of a run in child processes when the test binary is
// such a child process, and runs the tests otherwise.
func TestMain(m *testing.M) {
	harness.ChildMain()
	os.Exit(leakcheck.Run(m))
}
