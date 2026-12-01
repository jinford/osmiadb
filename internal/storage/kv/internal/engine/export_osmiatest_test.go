//go:build osmiatest

package engine

// SetDropDeleteMarks turns on or off the deliberate defect that makes the
// flush drop every delete mark.
func SetDropDeleteMarks(on bool) { dropDeleteMarks = on }
