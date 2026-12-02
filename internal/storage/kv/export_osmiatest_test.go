//go:build osmiatest

package kv

// SetSkipReport turns on or off the deliberate defect that makes the owner
// goroutine end after a break without OnBroken.
func SetSkipReport(on bool) { skipReport = on }
