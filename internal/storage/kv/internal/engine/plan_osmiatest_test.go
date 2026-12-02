//go:build osmiatest

package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/vfs"
)

// TestTheCheckOfTheBytesFindsABoundWithoutTheOverheadOfTheFiles makes the
// bound of the bytes of a step leave out the fixed amount of each new file.
// A step that cuts its output into more files than its input had then
// writes more than its bound, and the check of the test-only build breaks
// the engine (SE-11).
func TestTheCheckOfTheBytesFindsABoundWithoutTheOverheadOfTheFiles(t *testing.T) {
	noFileOverhead = true
	t.Cleanup(func() { noFileOverhead = false })
	e := mustOpen(t, options(vfs.NewMem(), bigLevel6Fixed(), nil))
	_, err := fillLevel6(t, e, 64<<10, func(Result, int64) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "SE-11") || !errors.Is(e.fs.Err(), err) {
		t.Fatalf("the steps with the defect returned %v, want the break of the check of the bytes", err)
	}
}

// TestTheCheckOfTheThresholdFindsAThresholdThatIgnoresTheTarget makes
// StepBytesMax take BaseSize for the base level, as StepBytesWorst does,
// with a level 6 above the bound of StepBytesWorst. A merge of level 0 that
// reads more of the base level may write more than that threshold, and the
// check of the test-only build breaks the engine.
func TestTheCheckOfTheThresholdFindsAThresholdThatIgnoresTheTarget(t *testing.T) {
	quickChecks(t)
	thresholdIgnoresTarget = true
	t.Cleanup(func() { thresholdIgnoresTarget = false })
	e := mustOpen(t, options(vfs.NewMem(), bigLevel6Fixed(), nil))
	_, err := fillLevel6(t, e, 2<<20, func(Result, int64) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "threshold") {
		t.Fatalf("the steps with the defect returned %v, want the break of the check of the threshold", err)
	}
}

// quickChecks turns off the checks of the reads and of the references after
// each step, which read each key of the state, for a test whose state is
// large. The checks of the runs and of the bytes stay.
func quickChecks(t *testing.T) {
	noReadCheck, noRefCheck = true, true
	t.Cleanup(func() { noReadCheck, noRefCheck = false, false })
}
