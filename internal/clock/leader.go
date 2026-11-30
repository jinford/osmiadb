package clock

import (
	"sync"
	"time"

	"github.com/jinford/osmiadb/internal/testport"
)

// Leader is the clock of the leader. Its time never goes back. Now returns
// the later of two times: the time of the clock under it, and the last time
// that it returned. When the clock under it goes back, Now returns the last
// time again, until that clock passes it. When the clock under it jumps
// forward, the time of the Leader jumps with it, and stays there when the
// clock comes back.
//
// The leader reads the leader time of each entry from its Leader. It reads
// the time and gives the entry its LSN under one lock, so that the leader
// times in LSN order do not go back. After a restart, the leader starts its
// Leader at the leader time of the last committed entry, so that the leader
// time does not go back across the restart either.
//
// A Leader is safe for concurrent use. The times that Now returns follow the
// order of the calls.
type Leader struct {
	base Clock

	mu   sync.Mutex
	last time.Time
}

var _ Clock = (*Leader)(nil)

// NewLeader returns a Leader on the clock base whose times are never before
// floor. floor is the leader time of the last entry in the state: the
// leader time that the State Machine has after it applied every committed
// entry. The zero floor is the empty state, and puts no bound on the times.
func NewLeader(base Clock, floor time.Time) *Leader {
	return &Leader{base: base, last: wall(floor)}
}

// defectLeaderTimeGoesBack is the defect switch that makes Now return the
// time of the clock under the Leader, also when that time is before the last
// time that Now returned. The leader time then goes back with that clock.
const defectLeaderTimeGoesBack = "leader_time_goes_back"

// Now returns the time of the clock under the Leader, or the last time that
// Now returned when that time is later. Before the first call, the floor
// stands for the last time.
func (l *Leader) Now() time.Time {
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
// The leader time is a wall clock time, so the Leader compares wall clock
// times only.
func wall(t time.Time) time.Time { return t.Round(0) }
