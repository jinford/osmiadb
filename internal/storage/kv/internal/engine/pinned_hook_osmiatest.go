//go:build osmiatest

package engine

// onMove, when it is not nil, runs at each point of the move of a pinned
// memtable. A test sets it to read or to close a snapshot at a chosen point.
var onMove func(movePoint)

// moveHook runs onMove at the point p.
func moveHook(p movePoint) {
	if onMove != nil {
		onMove(p)
	}
}

// The deliberate defects of the tests of the move. Only the test-only build
// has them.
var (
	// splitMove makes the change of the form of a moved memtable two
	// changes: the reads first read a memtable with no batch, and then the
	// file.
	splitMove bool
	// noMove makes the engine move no pinned memtable, so that their memory
	// grows above the limit.
	noMove bool
)
