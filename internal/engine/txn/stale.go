package txn

import (
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/testport"
)

// defectStaleSnapshot is the defect of the test-only build that gives a
// transaction that does not run alone, or a query, the view of the state
// that the leader took for the snapshot before it. That view can miss the
// last commit, so a transaction or a query that starts after a commit
// returned can read the state without it.
const defectStaleSnapshot = "snapshot_misses_last_commit"

// staleView returns view, which the leader took for a snapshot. Under the
// defect defectStaleSnapshot, it returns the view that it kept at the
// snapshot before, and keeps view for the next snapshot. The registry of
// the snapshots gets the LSN of the view that staleView returns, so the
// conflict check of a batch still holds. A batch that runs alone holds the
// token of serial, and reads the last committed state: the defect acts only
// while no one holds the token.
func (l *Leader) staleView(view *statemachine.View) *statemachine.View {
	if !testport.Enabled || !testport.Defect(defectStaleSnapshot) || len(l.serial) > 0 {
		return view
	}
	l.staleMu.Lock()
	defer l.staleMu.Unlock()
	if l.stale == nil {
		// The first snapshot under the defect keeps a second view of the
		// same state for the next one.
		if next, err := l.views.View(); err == nil {
			l.stale = next
		}
		return view
	}
	old := l.stale
	l.stale = view
	return old
}
