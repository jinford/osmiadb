// Package mem is the Log Layer for --in-memory. It keeps the entries in
// memory, and commits each entry when it receives it. It writes nothing to
// the disk, so the entries end with the process.
package mem

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// Log is the Log Layer for --in-memory. It keeps every entry after the last
// checkpoint. The zero value is not usable. Call New.
type Log struct {
	mu sync.Mutex
	// changed is closed, and replaced by a new channel, when an entry
	// commits, and at Close.
	changed chan struct{}
	closed  bool
	running bool
	// checkpointed is the LSN of the last checkpoint, or 0.
	checkpointed statemachine.LSN
	// entries holds the entries after the last checkpoint. entries[i] has
	// the LSN checkpointed + 1 + i. The Log never changes an entry after
	// Append.
	entries [][]byte
}

var _ loglayer.Log = (*Log)(nil)

// New returns a Log with no entries.
func New() *Log {
	return &Log{changed: make(chan struct{})}
}

// last returns the LSN of the last entry. l.mu must be held.
func (l *Log) last() statemachine.LSN {
	return l.checkpointed + statemachine.LSN(len(l.entries))
}

// notify wakes the Run that waits for a change. l.mu must be held.
func (l *Log) notify() {
	close(l.changed)
	l.changed = make(chan struct{})
}

// Append receives the entry, and commits it at once.
func (l *Log) Append(ctx context.Context, data []byte) (statemachine.LSN, error) {
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("append an entry: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0, loglayer.ErrClosed
	}
	l.entries = append(l.entries, bytes.Clone(data))
	l.notify()
	return l.last(), nil
}

// WaitCommitted returns nil when Append gave lsn, because the Log commits
// each entry when it receives it.
func (l *Log) WaitCommitted(_ context.Context, lsn statemachine.LSN) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return loglayer.ErrClosed
	}
	if lsn == 0 || lsn > l.last() {
		return fmt.Errorf("wait for the commit of the entry at LSN %d: no entry has this LSN, and the last LSN is %d", lsn, l.last())
	}
	return nil
}

// CommittedLSN returns the LSN of the last entry.
func (l *Log) CommittedLSN() statemachine.LSN {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last()
}

// errRunning is the error of a second Run while one runs.
var errRunning = errors.New("the log layer passes entries to a state machine already, and passes them to one state machine at a time")

// Run passes the committed entries to sm.
func (l *Log) Run(ctx context.Context, sm loglayer.StateMachine) error {
	l.mu.Lock()
	switch {
	case l.closed:
		l.mu.Unlock()
		return loglayer.ErrClosed
	case l.running:
		l.mu.Unlock()
		return errRunning
	}
	l.running = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.running = false
		l.mu.Unlock()
	}()

	next := sm.AppliedLSN() + 1
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return loglayer.ErrClosed
		}
		if last := l.last(); next > last+1 {
			l.mu.Unlock()
			return fmt.Errorf("pass entries to the state machine: the state machine applied up to LSN %d, after the last committed LSN %d", next-1, last)
		}
		if next <= l.checkpointed {
			checkpointed := l.checkpointed
			l.mu.Unlock()
			return diskerr.Corrupted(fmt.Errorf("pass the entry at LSN %d to the state machine: the log layer keeps the entries after the checkpoint at LSN %d, and the state is at LSN %d", next, checkpointed, next-1))
		}
		if next > l.last() {
			changed := l.changed
			l.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-changed:
			}
			continue
		}
		// The entries do not change after Append, and Checkpointed puts the
		// entries that it keeps in a new slice, so the entries are safe to
		// read without the lock.
		first := next
		pending := l.entries[first-l.checkpointed-1:]
		l.mu.Unlock()
		for i, data := range pending {
			if err := ctx.Err(); err != nil {
				return err
			}
			lsn := first + statemachine.LSN(i)
			if err := sm.Apply(lsn, data); err != nil {
				return fmt.Errorf("pass the entry at LSN %d to the state machine: %w", lsn, err)
			}
			next = lsn + 1
		}
	}
}

// Checkpointed drops the entries up to lsn.
func (l *Log) Checkpointed(lsn statemachine.LSN) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.closed:
		return loglayer.ErrClosed
	case lsn > l.last():
		return fmt.Errorf("drop the entries of the checkpoint at LSN %d: the last committed LSN is %d, and a checkpoint cannot be after it", lsn, l.last())
	case lsn <= l.checkpointed:
		return nil
	}
	l.entries = slices.Clone(l.entries[lsn-l.checkpointed:])
	l.checkpointed = lsn
	return nil
}

// Close drops every entry.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return loglayer.ErrClosed
	}
	l.closed = true
	l.entries = nil
	l.notify()
	return nil
}
