package txn

import (
	"sync"
	"time"

	"github.com/osmiadb/osmia/internal/statemachine"
)

// Snapshots is the registry of the live snapshots: the states that the
// transactions and the queries in progress read. Its methods are safe for
// concurrent use.
type Snapshots struct {
	mu   sync.Mutex
	live map[*Snapshot]struct{}
}

// Snapshot is one live snapshot.
type Snapshot struct {
	// LSN is the LSN of the state that the snapshot reads.
	LSN statemachine.LSN
	// Taken is the leader time at which the leader took the snapshot.
	Taken time.Time
}

func newSnapshots() *Snapshots { return &Snapshots{live: map[*Snapshot]struct{}{}} }

// add registers the snapshot of the state at lsn that the leader took at
// the leader time taken.
func (s *Snapshots) add(lsn statemachine.LSN, taken time.Time) *Snapshot {
	snap := &Snapshot{LSN: lsn, Taken: taken}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[snap] = struct{}{}
	return snap
}

// release removes snap from the registry.
func (s *Snapshots) release(snap *Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.live, snap)
}

// Oldest returns the live snapshot with the lowest LSN, and false when no
// snapshot lives. The writes of an entry after its LSN are not read by any
// live snapshot.
func (s *Snapshots) Oldest() (Snapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var oldest *Snapshot
	for snap := range s.live {
		if oldest == nil || snap.LSN < oldest.LSN {
			oldest = snap
		}
	}
	if oldest == nil {
		return Snapshot{}, false
	}
	return *oldest, true
}

// Len returns the number of the live snapshots.
func (s *Snapshots) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.live)
}
