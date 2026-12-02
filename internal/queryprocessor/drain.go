package queryprocessor

import (
	"context"
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// maxInProgress is the limit of the transactions and the queries in
// progress, for the whole instance. One is in progress from begin to end.
const maxInProgress = 1000

// begin counts a transaction or a query of the kind kind that starts. It
// fails with LEADER_UNAVAILABLE after Drain began, and with SERVER_BUSY when
// maxInProgress transactions and queries are in progress. A begin that
// fails counts nothing. The caller calls end with the same kind when the
// transaction or the query ends.
func (p *Processor) begin(kind string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.draining {
		return dberr.New(reasons.LeaderUnavailable, "the server is stopping, and starts no new transaction or query")
	}
	if p.active >= maxInProgress {
		return dberr.New(reasons.ServerBusy, fmt.Sprintf("the server did not run the request, because %d transactions and queries are in progress, at the limit of %d", p.active, maxInProgress),
			dberr.Field(reasons.MetadataLimit, "transactions_in_progress"))
	}
	p.active++
	p.kinds[kind]++
	p.metrics.InProgress(kind, p.kinds[kind])
	return nil
}

// end counts the end of a transaction or a query of the kind kind that
// begin counted.
func (p *Processor) end(kind string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.active--
	p.kinds[kind]--
	p.metrics.InProgress(kind, p.kinds[kind])
	if p.active == 0 && p.idle != nil {
		close(p.idle)
		p.idle = nil
	}
}

// Drain makes the Query Processor refuse each new transaction and query with
// LEADER_UNAVAILABLE. Then it waits until the transactions and the queries
// in progress end, and returns nil. It returns an error when ctx ends first.
// After Drain returned nil, no transaction and no query reads the state.
func (p *Processor) Drain(ctx context.Context) error {
	p.mu.Lock()
	p.draining = true
	if p.active == 0 {
		p.mu.Unlock()
		return nil
	}
	if p.idle == nil {
		p.idle = make(chan struct{})
	}
	idle, active := p.idle, p.active
	p.mu.Unlock()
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
// Layer or for the State Machine when it is called: the commits that hand
// their entries to the Log Layer, and the commits whose entries it took.
// Each context is the one that the caller gave to ExecuteTx. The server
// calls StopWaiting when the limit of the wait after SIGTERM passes, and
// answers these commits before it closes their connections.
func (p *Processor) StopWaiting() []context.Context { return p.adj.StopWaiting() }
