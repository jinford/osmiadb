package txn

import (
	"context"
	"fmt"
	"sync"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// maxInProgress is the limit of the transactions and the queries in
// progress, for the whole instance. One is in progress from begin to end.
const maxInProgress = 1000

// begin counts a transaction or a query of the kind kind that starts. It
// fails with LEADER_UNAVAILABLE after Drain began, and with SERVER_BUSY when
// maxInProgress transactions and queries are in progress. A begin that
// fails counts nothing. The caller calls end with the same kind when the
// transaction or the query ends.
func (l *Leader) begin(kind string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.draining {
		return dberr.New(reasons.LeaderUnavailable, "the server is stopping, and starts no new transaction or query")
	}
	if l.active >= maxInProgress {
		return dberr.New(reasons.ServerBusy, fmt.Sprintf("the server did not run the request, because %d transactions and queries are in progress, at the limit of %d", l.active, maxInProgress),
			dberr.Field(reasons.MetadataLimit, "transactions_in_progress"))
	}
	l.active++
	l.kinds[kind]++
	l.metrics.InProgress(kind, l.kinds[kind])
	return nil
}

// end counts the end of a transaction or a query of the kind kind that
// begin counted.
func (l *Leader) end(kind string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.active--
	l.kinds[kind]--
	l.metrics.InProgress(kind, l.kinds[kind])
	if l.active == 0 && l.idle != nil {
		close(l.idle)
		l.idle = nil
	}
}

// Drain makes the leader refuse each new transaction and query with
// LEADER_UNAVAILABLE. Then it waits until the transactions and the queries
// in progress end, and returns nil. It returns an error when ctx ends first.
// After Drain returned nil, no transaction and no query reads the state.
func (l *Leader) Drain(ctx context.Context) error {
	l.mu.Lock()
	l.draining = true
	if l.active == 0 {
		l.mu.Unlock()
		return nil
	}
	if l.idle == nil {
		l.idle = make(chan struct{})
	}
	idle, active := l.idle, l.active
	l.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for the %d transactions and queries in progress: %w", active, ctx.Err())
	}
}

// StopWaiting ends the wait of each commit for the Log Layer. A commit whose
// entry the Log Layer has not committed returns COMMIT_RESULT_UNKNOWN at
// once, because the Log Layer took the entry and can still commit it. A
// commit whose entry is committed returns nil at once, without waiting for
// the State Machine to apply the entry. The commits that hand their entries
// to the Log Layer after StopWaiting do not wait either.
//
// StopWaiting returns the contexts of the commits that wait for the Log
// Layer when it is called: the commits that hand their entries to it, and
// the commits whose entries it took. Each context is the one that the
// caller gave to ExecuteTx. The server calls StopWaiting when the limit of
// the wait after SIGTERM passes, and answers these commits before it closes
// their connections.
func (l *Leader) StopWaiting() []context.Context {
	return l.waits.stop()
}

// waits holds the commits that wait for the Log Layer. Its methods are safe
// for concurrent use.
type waits struct {
	mu sync.Mutex
	// handing is the context of the commit that hands its entry to the Log
	// Layer now, or nil. One commit at a time hands its entry, because the
	// commit holds the token of serial.
	handing context.Context
	// byLSN holds the context of each commit whose entry the Log Layer
	// took, by the LSN of the entry, until the commit returns.
	byLSN map[statemachine.LSN]context.Context
	// limit ends when stop is called. Then no commit waits for the Log
	// Layer.
	limit context.Context
	pass  context.CancelFunc
}

func newWaits() *waits {
	w := &waits{byLSN: map[statemachine.LSN]context.Context{}}
	w.limit, w.pass = context.WithCancel(context.Background())
	return w
}

// handOver records that the commit of ctx hands its entry to the Log Layer.
// The caller calls handedOver when the Log Layer returns.
func (w *waits) handOver(ctx context.Context) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.handing = ctx
}

// handedOver records that the Log Layer took the entry that handOver
// recorded, and gave it lsn, when took is true. The commit then waits for
// the entry until done. When took is false, the Log Layer did not take the
// entry, and the commit waits for nothing.
func (w *waits) handedOver(lsn statemachine.LSN, took bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if took {
		w.byLSN[lsn] = w.handing
	}
	w.handing = nil
}

// done records that the commit of the entry at lsn returned.
func (w *waits) done(lsn statemachine.LSN) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.byLSN, lsn)
}

// until returns a context that ends when ctx ends, or when stop is called.
// The caller calls the function that until returns when it no longer waits.
func (w *waits) until(ctx context.Context) (context.Context, func()) {
	wctx, cancel := context.WithCancel(ctx)
	unhook := context.AfterFunc(w.limit, cancel)
	return wctx, func() {
		unhook()
		cancel()
	}
}

// passed reports whether stop was called.
func (w *waits) passed() bool { return w.limit.Err() != nil }

// stop ends the waits for the Log Layer, now and later, and returns the
// contexts of the commits that wait now.
func (w *waits) stop() []context.Context {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pass()
	ctxs := make([]context.Context, 0, len(w.byLSN)+1)
	if w.handing != nil {
		ctxs = append(ctxs, w.handing)
	}
	for _, ctx := range w.byLSN {
		ctxs = append(ctxs, ctx)
	}
	return ctxs
}
