//go:build !osmiatest

package kv

// skipReport is the deliberate defect of the tests that makes the owner
// goroutine end after a break without OnBroken. The release build has no
// deliberate defect.
const skipReport = false
