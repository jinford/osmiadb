// Package clock is the only way that the server reads the time. Code reads
// the time through a Clock, so that a test can give it another time. A
// goroutine that waits for a time waits on a Timer of the Clock, from
// NewTimer.
package clock

import (
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/osmiadb/osmia/internal/testkit/testport"
)

// Clock gives the current time.
type Clock interface {
	Now() time.Time
}

// Real is the clock of the operating system. In the test-only build, a test
// can stop it at a time and advance it through the control connection.
type Real struct{}

// Now returns the current time of the operating system.
func (Real) Now() time.Time { return testport.OSClock(time.Now()) }

// Virtual is a clock that a test can advance. Its time is the time of a base
// clock plus the total of the advances. It starts at the time of the base
// clock, and moves with it. It can only move forward.
type Virtual struct {
	base Clock

	mu      sync.Mutex
	advance time.Duration
}

// NewVirtual returns a Virtual that starts at the time of base.
func NewVirtual(base Clock) *Virtual { return &Virtual{base: base} }

// Now returns the time of the base clock plus the total of the advances.
func (v *Virtual) Now() time.Time {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.Now().Add(v.advance)
}

// maxAdvance is the largest total of the advances of a Virtual.
const maxAdvance = time.Duration(math.MaxInt64)

// Advance moves the clock forward by d, and returns the time after the move.
// It fails, and does not move the clock, when d is not positive, or when the
// total of the advances would pass maxAdvance.
func (v *Virtual) Advance(d time.Duration) (time.Time, error) {
	if d <= 0 {
		return time.Time{}, fmt.Errorf("the virtual clock moves only forward, and cannot advance by %s", d)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if d > maxAdvance-v.advance {
		return time.Time{}, fmt.Errorf("the virtual clock cannot advance by %s; the total advance would pass the limit of %s, and the clock has advanced by %s", d, maxAdvance, v.advance)
	}
	v.advance += d
	return v.base.Now().Add(v.advance), nil
}
