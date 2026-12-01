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
)
