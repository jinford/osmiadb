//go:build osmiatest

package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// TestTheCheckOfTheBytesFindsABoundWithoutTheOverheadOfTheFiles makes the
// bound of the bytes of a step leave out the fixed amount of each new file.
// A flush of one item with a key of base.MaxKeySize bytes writes a data file
// that holds the key three more times, in its index and its properties, so
// it writes more than its bound, and the check of the test-only build
// breaks the engine (SE-11).
func TestTheCheckOfTheBytesFindsABoundWithoutTheOverheadOfTheFiles(t *testing.T) {
	noFileOverhead = true
	t.Cleanup(func() { noFileOverhead = false })
	e := mustOpen(t, options(vfs.NewMem(), testFixed(), nil))
	mustWrite(t, e, "", set(strings.Repeat("k", base.MaxKeySize), "v"))
	if err := e.Freeze(); err != nil {
		t.Fatal(err)
	}
	_, err := e.Step()
	if err == nil || !strings.Contains(err.Error(), "SE-11") || !errors.Is(e.fs.Err(), err) {
		t.Fatalf("the flush with the defect returned %v, want the break of the check of the bytes", err)
	}
}

// TestTheCheckOfTheThresholdFindsAThresholdWithoutTheBaseLevel makes
// StepBytesMax leave out the data files of the base level from the bound of
// a merge of level 0. A merge of level 0 that rewrites data files of the
// base level may then write more than that threshold, and the check of the
// test-only build breaks the engine.
func TestTheCheckOfTheThresholdFindsAThresholdWithoutTheBaseLevel(t *testing.T) {
	quickChecks(t)
	thresholdWithoutBase = true
	t.Cleanup(func() { thresholdWithoutBase = false })
	e := mustOpen(t, options(vfs.NewMem(), bigLevel6Fixed(), nil))
	_, err := fillLevel6(t, e, 64<<10, func(Result, int64) error { return nil })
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
