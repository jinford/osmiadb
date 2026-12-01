package engine

// movePoint is a point of the move of a pinned memtable at which a test of
// the test-only build runs its hook.
type movePoint int

const (
	// moveStarts is before the move writes the file.
	moveStarts movePoint = iota + 1
	// beforeMoveSwitch is after the move wrote and opened the file, before
	// the change of the form that the reads read.
	beforeMoveSwitch
	// betweenMoveChanges is between the two changes of the deliberate
	// defect that splits the change in two.
	betweenMoveChanges
	// afterMoveSwitch is after the change of the form.
	afterMoveSwitch
)
