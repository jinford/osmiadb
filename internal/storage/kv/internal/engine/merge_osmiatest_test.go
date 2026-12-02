//go:build osmiatest

package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/manifest"
)

// withDefect turns on the deliberate defect at *on for the rest of the test.
func withDefect(t *testing.T, on *bool) {
	*on = true
	t.Cleanup(func() { *on = false })
}

// The tests below turn on a deliberate defect that removes one rule of the
// merges, and check that the regression test of the rule fails.

func TestTheRegressionTestOfAWideFileFindsAMoveThatIgnoresTheOverlap(t *testing.T) {
	withDefect(t, &moveIgnoresOverlap)
	err := checkWideFile(t)
	t.Logf("the check reports: %v", err)
	if err == nil {
		t.Fatal("the check passed a move of a file that overlaps more than the limit of the level after the destination")
	}
}

func TestTheRegressionTestOfAGapFindsAnOutputAcrossASlice(t *testing.T) {
	withDefect(t, &noGapCut)
	err := checkGap(t)
	t.Logf("the check reports: %v", err)
	if err == nil {
		t.Fatal("the check passed a new file across a slice of the destination that is not an input")
	}
}

func TestTheTestOfAMovedFileFindsAnOutputAcrossIt(t *testing.T) {
	withDefect(t, &noGapCut)
	err := checkMovedGap(t)
	t.Logf("the check reports: %v", err)
	if err == nil {
		t.Fatal("the check passed a new file across a moved file")
	}
}

func TestTheRegressionTestOfTheBaseLevelFindsAMergeOfLevel0First(t *testing.T) {
	withDefect(t, &level0First)
	err := checkAboveTheBase(t)
	t.Logf("the check reports: %v", err)
	if err == nil {
		t.Fatal("the check passed a merge of level 0 while a level above the base level holds data")
	}
}

// TestTheTestOfThePlacesFindsALevel0RunTakenForALevel takes the places older
// than a run of level 0 for those of a level: the runs of level 0 before it
// are left out.
func TestTheTestOfThePlacesFindsALevel0RunTakenForALevel(t *testing.T) {
	withDefect(t, &level0AsLevel)
	s := keyState(t, [manifest.NumLevels][][]string{0: {{"a"}, {"b"}}})
	if olderHolds(s, place{level: 0, run: 1}, []byte("a")) {
		t.Fatal("with the defect, the run before a run of level 0 still counts as an older place")
	}
}

// TestAMergeThatLosesAnItemBreaksTheEngine makes a merge leave out an item
// that it neither writes nor drops. The counts of the items do not add up:
// the engine breaks with an error of a defect, before it switches the
// manifest.
func TestAMergeThatLosesAnItemBreaksTheEngine(t *testing.T) {
	withDefect(t, &loseItem)
	mem := vfs.NewMem()
	b := &breaks{}
	e := mustOpen(t, options(mem, mergeFixed(), b))
	layout(t, e, levelSpecs{0: {{file(val("a", "0"), val("b", "0"))}, {file(val("a", "1"), mark("b"), val("c", "1"))}}})
	gen := e.current().Generation()
	err := runStep(e, mergeLevel0)
	if err == nil || !strings.Contains(err.Error(), "read 5 items, and wrote 1 and dropped 3") || errors.Is(err, diskerr.ErrWriteFailed) || errors.Is(err, diskerr.ErrDataCorrupted) {
		t.Fatalf("a merge that loses an item = %v, want an error of a defect that gives the counts", err)
	}
	if b.count() != 1 || e.current().Generation() != gen {
		t.Fatalf("the owner heard of %d breaks, and the generation moved from %d to %d", b.count(), gen, e.current().Generation())
	}
}

// TestTheCheckOfTheReadsFindsAMergeThatDropsAMarkThatHidesAValue makes a
// merge drop each delete mark. A mark that hides a value of an older level
// goes, the value comes back, and the check of the reads after the step
// breaks the engine (SE-3).
func TestTheCheckOfTheReadsFindsAMergeThatDropsAMarkThatHidesAValue(t *testing.T) {
	withDefect(t, &dropMergeMarks)
	e := mustOpen(t, options(vfs.NewMem(), mergeFixed(), nil))
	layout(t, e, levelSpecs{
		3: {{file(mark("a"), val("b", "3"))}},
		4: {{file(val("b", "4"))}},
		5: {{file(val("a", "5"))}},
	})
	err := runStep(e, pushDown(3))
	if err == nil || !strings.Contains(err.Error(), "SE-3") {
		t.Fatalf("a push-down that drops a needed mark = %v, want the error of the check of the reads", err)
	}
}

// TestTheCheckOfTheRunsFindsASliceWiderThanItsFile gives the check of the
// runs a state whose slice reaches past the largest key of its data file
// (SE-4).
func TestTheCheckOfTheRunsFindsASliceWiderThanItsFile(t *testing.T) {
	e := mustOpen(t, options(vfs.NewMem(), mergeFixed(), nil))
	layout(t, e, levelSpecs{3: {{fileSpec{items: []base.Item{val("a", "3"), val("b", "3")}, ranges: []base.Range{keyRange("a", "c")}}}}})
	if err := runRules(e, e.current(), true); err == nil || !strings.Contains(err.Error(), "not within the keys") {
		t.Fatalf("the check of a slice wider than its file = %v, want an error", err)
	}
}

// TestTheCheckOfTheOverlapsFindsAMoveOfAWideFile gives the check of the
// overlaps a step that moved a data file into level 5 across more than the
// limit of level 6.
func TestTheCheckOfTheOverlapsFindsAMoveOfAWideFile(t *testing.T) {
	withDefect(t, &moveIgnoresOverlap)
	f := mergeFixed()
	f.OverlapMax = 1
	e := mustOpen(t, options(vfs.NewMem(), f, nil))
	layout(t, e, levelSpecs{
		4: {{file(val("a", "4"), val("z", "4"))}},
		6: {{file(val("b", "6")), file(val("c", "6"))}},
	})
	err := runStep(e, pushDown(4))
	if err == nil || !strings.Contains(err.Error(), "more than the limit") {
		t.Fatalf("a move of a wide file = %v, want the error of the check of the overlaps", err)
	}
}
