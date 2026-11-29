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

	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/statemachine"
)

// Log is the Log Layer for --in-memory. It keeps every entry after the last
// snapshot. The zero value is not usable. Call New.
type Log struct {
	mu sync.Mutex
	// changed is closed, and replaced by a new channel, when an entry
	// commits, when the snapshot changes, and at Close.
	changed chan struct{}
	closed  bool
	running bool
	// snapshot is the last snapshot. Its LSN is 0 when there is none.
	snapshot statemachine.Snapshot
	// entries holds the entries after the snapshot. entries[i] has the LSN
	// snapshot.LSN + 1 + i. The Log never changes an entry after Append.
	entries [][]byte
}

var _ loglayer.Log = (*Log)(nil)

// New returns a Log with no entries.
func New() *Log {
	return &Log{changed: make(chan struct{})}
}

// last returns the LSN of the last entry. l.mu must be held.
func (l *Log) last() statemachine.LSN {
	return l.snapshot.LSN + statemachine.LSN(len(l.entries))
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
		if next <= l.snapshot.LSN {
			snap := l.snapshot
			l.mu.Unlock()
			if err := sm.Restore(snap); err != nil {
				return fmt.Errorf("pass the snapshot at LSN %d to the state machine: %w", snap.LSN, err)
			}
			next = snap.LSN + 1
			continue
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
		// The entries do not change after Append, and SaveSnapshot puts the
		// entries that it keeps in a new slice, so the entries are safe to
		// read without the lock.
		first := next
		pending := l.entries[first-l.snapshot.LSN-1:]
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

// SaveSnapshot keeps s, and drops the entries up to s.LSN.
func (l *Log) SaveSnapshot(s statemachine.Snapshot) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.closed:
		return loglayer.ErrClosed
	case s.LSN <= l.snapshot.LSN:
		return fmt.Errorf("save the snapshot at LSN %d: the log layer keeps a snapshot at LSN %d, and a new snapshot must be after it", s.LSN, l.snapshot.LSN)
	case s.LSN > l.last():
		return fmt.Errorf("save the snapshot at LSN %d: the last committed LSN is %d, and a snapshot cannot be after it", s.LSN, l.last())
	}
	l.entries = slices.Clone(l.entries[s.LSN-l.snapshot.LSN:])
	l.snapshot = statemachine.Snapshot{LSN: s.LSN, Data: bytes.Clone(s.Data)}
	l.notify()
	return nil
}

// Close drops every entry and the snapshot.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return loglayer.ErrClosed
	}
	l.closed = true
	l.entries = nil
	l.snapshot = statemachine.Snapshot{}
	l.notify()
	return nil
}
