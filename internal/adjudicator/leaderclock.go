package adjudicator

import (
	"sync"
	"time"

	"github.com/osmiadb/osmia/internal/environment/clock"
	"github.com/osmiadb/osmia/internal/testkit/testport"
)

// LeaderClock is the clock of the leader time: the commit timestamp of each
// entry, and the time of each snapshot. Its time never goes back. Now
// returns the later of two times: the time of the clock under it, and the
// last time that it returned. When the clock under it goes back, Now returns
// the last time again, until that clock passes it. When the clock under it
// jumps forward, the time of the LeaderClock jumps with it, and stays there
// when the clock comes back.
//
// The Adjudicator reads the leader time of each entry from its LeaderClock.
// It reads the time and gives the entry its LSN under one lock, so that the
// leader times in LSN order do not go back. A new term starts its LeaderClock
// at the leader time of the last committed entry, so that the leader time
// does not go back across a restart or a change of the leader either.
//
// A LeaderClock is safe for concurrent use. The times that Now returns follow
// the order of the calls.
type LeaderClock struct {
	base clock.Clock

	mu   sync.Mutex
	last time.Time
}

var _ clock.Clock = (*LeaderClock)(nil)

// NewLeaderClock returns a LeaderClock on the clock base whose times are never
// before floor. floor is the leader time of the last entry in the state: the
// leader time that the State Machine has after it applied every committed
// entry. The zero floor is the empty state, and puts no bound on the times.
func NewLeaderClock(base clock.Clock, floor time.Time) *LeaderClock {
	return &LeaderClock{base: base, last: wall(floor)}
}

// defectLeaderTimeGoesBack is the defect switch that makes Now return the
// time of the clock under the LeaderClock, also when that time is before the
// last time that Now returned. The leader time then goes back with that clock.
const defectLeaderTimeGoesBack = "leader_time_goes_back"

// Now returns the time of the clock under the LeaderClock, or the last time
// that Now returned when that time is later. Before the first call, the floor
// stands for the last time.
func (l *LeaderClock) Now() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := wall(l.base.Now())
	goesBack := testport.Enabled && testport.Defect(defectLeaderTimeGoesBack)
	if t.Before(l.last) && !goesBack {
		return l.last
	}
	l.last = t
	return t
}

// wall returns t without its monotonic clock reading. When two times both
// have a monotonic reading, Before compares those readings and ignores the
// wall clock. The monotonic reading does not follow a jump of the wall
// clock, so a comparison of two such times does not see the clock go back.
// The leader time is a wall clock time, so the LeaderClock compares wall
// clock times only.
func wall(t time.Time) time.Time { return t.Round(0) }
