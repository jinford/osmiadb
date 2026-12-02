//go:build osmiatest

package kv

// skipReport is the deliberate defect of the tests that makes the owner
// goroutine end after a break without OnBroken. Only the test-only build
// has it.
var skipReport bool
