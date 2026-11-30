package txn

import (
	"context"
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// begin counts a transaction or a query that starts. It fails with
// LEADER_UNAVAILABLE after Drain began. The caller calls end when the
// transaction or the query ends.
func (l *Leader) begin() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.draining {
		return dberr.New(reasons.LeaderUnavailable, "the server is stopping, and starts no new transaction or query")
	}
	l.active++
	return nil
}

// end counts the end of a transaction or a query that begin counted.
func (l *Leader) end() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.active--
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
