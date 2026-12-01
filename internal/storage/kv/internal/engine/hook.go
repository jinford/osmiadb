package engine

// swapPoint is a point of the switch of a flush at which a test of the
// test-only build runs its hook.
type swapPoint int

const (
	// beforeSwap is after the new manifest is durable, before the change of
	// the state in memory and of the memtables.
	beforeSwap swapPoint = iota + 1
	// betweenChanges is between the two changes of the deliberate defect
	// that splits the change in two.
	betweenChanges
	// afterSwap is after the change, before the switch removes the files
	// that nothing keeps.
	afterSwap
)
