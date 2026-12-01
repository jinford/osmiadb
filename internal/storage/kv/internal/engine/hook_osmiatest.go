//go:build osmiatest

package engine

// onSwap, when it is not nil, runs at each point of the switch of a flush.
// A test sets it to make a snapshot at a chosen point.
var onSwap func(swapPoint)

// hook runs onSwap at the point p.
func hook(p swapPoint) {
	if onSwap != nil {
		onSwap(p)
	}
}

// onStep, when it is not nil, gets the counts of each merge and push-down
// that ends with no failure.
var onStep func(mergeStats)

// stepDone gives the counts of a merge or a push-down to onStep.
func stepDone(s mergeStats) {
	if onStep != nil {
		onStep(s)
	}
}

// The deliberate defects of the tests. Each one breaks one rule, so that a
// test shows that its check finds the break. Only the test-only build has
// them.
var (
	// splitSwap makes the switch of a flush two changes: it drops the
	// flushed memtable first, and switches the state in a second change.
	splitSwap bool
	// dropDeleteMarks makes the flush drop every delete mark, also when an
	// older slice holds its key.
	dropDeleteMarks bool
	// level0AsLevel makes the places older than a run of level 0 the levels
	// 1 to 6 only, as for a level, with no older run of level 0.
	level0AsLevel bool
	// level0First puts the merge of level 0 before the push-downs in the
	// order of the steps.
	level0First bool
	// moveIgnoresOverlap moves a data file whatever it overlaps in the level
	// after the destination.
	moveIgnoresOverlap bool
	// noGapCut makes a merge write a new file across a slice of the
	// destination that is not a new file.
	noGapCut bool
	// dropMergeMarks makes a merge drop every delete mark, and count it as
	// dropped.
	dropMergeMarks bool
	// loseItem makes a merge leave out one item that it neither writes nor
	// counts as dropped.
	loseItem bool
)
