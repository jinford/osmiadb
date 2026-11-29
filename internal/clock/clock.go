// Package clock is the only way that the server reads the time. Code reads
// the time through a Clock, so that a test can give it another time.
package clock

import "time"

// Clock gives the current time.
type Clock interface {
	Now() time.Time
}

// Real is the clock of the operating system.
type Real struct{}

// Now returns the current time of the operating system.
func (Real) Now() time.Time { return time.Now() }
