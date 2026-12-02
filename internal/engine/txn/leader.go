// Package txn runs the transactions of the leader: the batch transactions
// of ExecuteTx and the reads of Query.
//
// A transaction reads a view of the state at its snapshot, and keeps its
// writes in a buffer that its later statements read. Its commit turns the
// buffer into one entry, appends the entry to the Log Layer, waits until the
// Log Layer commits it, and waits until the State Machine applied it. So a
// transaction or a query that starts after the commit returned reads the
// writes.
//
// The batches run at the same time, each on its own snapshot. The commits
// are serial: a commit checks that no entry after the snapshot of its
// transaction wrote into a range that the transaction read, and appends its
// entry, while no other commit does. So the transactions are serializable
// in the order of the LSNs of their entries. A batch that conflicts runs
// again from a new snapshot. A short batch that keeps conflicting then runs
// alone, from its snapshot to the append of its entry, so it commits. A long
// batch that keeps conflicting fails with TX_CONFLICT.
package txn

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// Config is what the leader runs on.
type Config struct {
	// Log is the Log Layer to which the leader appends the entries.
	Log loglayer.Log
	// Views gives the state of the State Machine that Log feeds.
	Views *statemachine.Views
	// Clock is the clock under the leader time. The leader also measures
	// the time of the commits with it.
	Clock clock.Clock
	// Metrics records the metrics of the transactions. It is nil when no
	// metric is recorded.
	Metrics Metrics
}

// Leader runs the transactions and the queries. Its methods are safe for
// concurrent use.
type Leader struct {
	log       loglayer.Log
	views     *statemachine.Views
	clock     *clock.Leader
	wall      clock.Clock
	metrics   Metrics
	snapshots *Snapshots

	// serial holds one token. A commit holds it while it checks the
	// conflicts of its transaction and appends the entry. A batch that runs
	// alone holds it from its snapshot to the append of its entry.
	serial chan struct{}
	// appended is the LSN of the last entry that the leader appended. Only
	// the holder of the token of serial uses it.
	appended logentry.LSN
	// history is the history of the committed writes. Only the holder of
	// the token of serial uses it.
	history history
	// ids gives the object IDs of the new objects.
	ids objectIDs
	// holding is true while a batch waits at the hold point of the
	// test-only build.
	holding atomic.Bool
	// stale is the view that a defect of the test-only build gives to the
	// next snapshot, or nil. staleMu guards it.
	staleMu sync.Mutex
	stale   *statemachine.View

	// mu guards the fields of the drain.
	mu sync.Mutex
	// active counts the transactions and the queries in progress.
	active int
	// kinds counts the transactions and the queries in progress of each
	// kind of the metrics.
	kinds map[string]int
	// draining is true after Drain began. The leader then starts no new
	// transaction and no new query.
	draining bool
	// idle closes when active reaches 0 while Drain waits.
	idle chan struct{}
	// waits holds the commits that wait for the Log Layer.
	waits *waits
}

// Start starts the leader on the state of c.Views. The State Machine must
// have applied every entry that c.Log committed, so that the leader time of
// the next entry does not go back from the last one. When the state has no
// catalog, Start commits the entry that starts it.
func Start(ctx context.Context, c Config) (*Leader, error) {
	committed := c.Log.CommittedLSN()
	applied, err := c.Views.Applied()
	if err != nil {
		return nil, fmt.Errorf("start the leader: %w", err)
	}
	if applied < committed {
		return nil, fmt.Errorf("start the leader: the state machine applied the entries up to LSN %d, and the log layer committed the entries up to LSN %d", applied, committed)
	}
	leaderClock := clock.NewLeader(c.Clock, c.Views.LeaderTime())
	l := &Leader{
		log:       c.Log,
		views:     c.Views,
		clock:     leaderClock,
		wall:      c.Clock,
		metrics:   c.Metrics,
		snapshots: newSnapshots(leaderClock.Now),
		serial:    make(chan struct{}, 1),
		appended:  committed,
		history:   history{max: maxHistoryBytes},
		kinds:     map[string]int{},
		waits:     newWaits(),
	}
	if l.metrics == nil {
		l.metrics = noMetrics{}
	}
	l.metrics.TxHistorySize(0)
	if err := l.bootstrap(ctx); err != nil {
		return nil, fmt.Errorf("start the leader: %w", err)
	}
	// Each transaction reads a snapshot at the last entry or after it, so
	// the history needs no entry before.
	l.history.floor = l.appended
	return l, nil
}

// Snapshots returns the registry of the live snapshots.
func (l *Leader) Snapshots() *Snapshots { return l.snapshots }

// bootstrap commits the entry that starts the catalog, when the state has
// no id_counter key. Then the object IDs that the leader gives begin after
// the highest ID that the counter holds.
func (l *Leader) bootstrap(ctx context.Context) error {
	if err := l.lock(ctx); err != nil {
		return err
	}
	defer l.unlock()
	view, err := l.views.View()
	if err != nil {
		return err
	}
	value, found, err := view.Get(catalog.IDCounterKey())
	if cerr := view.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if found {
		l.ids.highest, err = catalog.DecodeIDCounter(value)
		return err
	}
	mutations, err := catalog.Bootstrap()
	if err != nil {
		return err
	}
	if err := l.appendEntry(ctx, mutations); err != nil {
		return err
	}
	l.ids.highest = catalog.PublicID
	return nil
}

// lock takes the token of serial. It fails when ctx ends first.
func (l *Leader) lock(ctx context.Context) error {
	select {
	case l.serial <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// unlock gives back the token of serial.
func (l *Leader) unlock() { <-l.serial }

// stateStopped is the error of a transaction or a query that cannot read
// the state, because the State Machine stopped after a failed write or
// closed.
func stateStopped() error {
	return dberr.New(reasons.LeaderUnavailable, "the state machine stopped, so the server runs no transaction and no query")
}

// snapshot waits until the State Machine applied the entries up to lsn, and
// returns a view of the state and its entry in the registry. The caller
// closes the view and releases the snapshot.
func (l *Leader) snapshot(ctx context.Context, lsn logentry.LSN) (*statemachine.View, *Snapshot, error) {
	if err := l.waitApplied(ctx, lsn); err != nil {
		return nil, nil, err
	}
	view, err := l.views.View()
	if err != nil {
		return nil, nil, stateStopped()
	}
	view = l.staleView(view)
	return view, l.snapshots.add(view.LSN(), l.clock.Now()), nil
}

// waitApplied waits until the State Machine applied the entries up to lsn.
// It fails when ctx ends first, and when the State Machine stopped.
func (l *Leader) waitApplied(ctx context.Context, lsn logentry.LSN) error {
	select {
	case <-l.views.Wait(lsn):
	case <-ctx.Done():
		return ctx.Err()
	}
	if _, err := l.views.Applied(); err != nil {
		return stateStopped()
	}
	return nil
}
