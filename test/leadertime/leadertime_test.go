// Package leadertime_test checks, in the process, that the leader time does
// not go back (TX-7): not when the clock of the operating system goes back,
// and not across a restart. The node in the test is the WAL Log Layer and
// the State Machine on one disk in memory. The test stands in for the
// leader: it reads the leader time of each entry from a clock.Leader on a
// clock that it sets, and appends the entry to the Log Layer.
package leadertime_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jinford/osmiadb/internal/clock"
	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/loglayer/wal"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// waitLimit is the longest time that the test waits for the node.
const waitLimit = 30 * time.Second

// walDir is the directory of the WAL on the disk of the node.
const walDir = "wal"

var t0 = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// osClock stands in for the clock of the operating system. The test sets it
// to any time, also to an earlier one.
type osClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *osClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *osClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// TestLeaderTimeDoesNotGoBackAcrossClockJumpsAndRestarts sets the clock of
// the operating system back while the node runs, and before each restart.
// After each restart, the node replays the WAL into a new State Machine,
// and the leader starts its clock at the leader time of that state. The
// test checks that no leader time is before an earlier one, as the leader
// reads them and as the WAL keeps them in LSN order.
func TestLeaderTimeDoesNotGoBackAcrossClockJumpsAndRestarts(t *testing.T) {
	disk := vfs.NewMem()
	sys := &osClock{now: t0}
	// used holds the leader times that the leader used, in LSN order.
	var used []time.Time
	appendAt := func(n *node, clockAt time.Time) {
		t.Helper()
		sys.set(clockAt)
		at := n.appendEntry(t, len(used)+1)
		for i, earlier := range used {
			if at.Before(earlier) {
				t.Fatalf("the clock of the operating system is at %s, and the leader time of the entry at LSN %d is %s, which is before the leader time %s of the entry at LSN %d", clockAt, len(used)+1, at, earlier, i+1)
			}
		}
		used = append(used, at)
	}
	restart := func(n *node, gen int, clockAt time.Time) *node {
		t.Helper()
		n.close(t)
		last := used[len(used)-1]
		if !clockAt.Before(last) {
			t.Fatalf("the test sets the clock to %s for the restart, which must be before the last leader time %s", clockAt, last)
		}
		sys.set(clockAt)
		next := startNode(t, disk, sys, gen)
		if got := next.sm.leaderTimes(); len(got) != len(used) {
			t.Fatalf("after the restart, the state machine has %d entries, want the %d committed entries", len(got), len(used))
		}
		return next
	}

	n := startNode(t, disk, sys, 1)
	appendAt(n, t0)
	appendAt(n, t0.Add(time.Second))
	appendAt(n, t0.Add(-time.Hour))
	appendAt(n, t0.Add(time.Millisecond))
	appendAt(n, t0.Add(2*time.Second))

	n = restart(n, 2, t0.Add(-24*time.Hour))
	appendAt(n, t0.Add(-24*time.Hour))
	appendAt(n, t0.Add(3*time.Second))
	appendAt(n, t0.Add(-time.Minute))

	n = restart(n, 3, t0.Add(-48*time.Hour))
	appendAt(n, t0.Add(-48*time.Hour))
	appendAt(n, t0.Add(4*time.Second))

	// The last restart replays every entry. The leader times in the WAL, in
	// LSN order, are the ones that the leader used.
	n = restart(n, 4, t0.Add(-72*time.Hour))
	got := n.sm.leaderTimes()
	for i := range used {
		if !got[i].Equal(used[i]) {
			t.Fatalf("the WAL keeps the leader time %s for the entry at LSN %d, want %s", got[i], i+1, used[i])
		}
		if i > 0 && got[i].Before(got[i-1]) {
			t.Fatalf("the leader time %s of the entry at LSN %d is before the leader time %s of the entry at LSN %d", got[i], i+1, got[i-1], i)
		}
	}
	n.close(t)
	t.Log("covers invariant TX-7")
}

// node is the WAL Log Layer, a State Machine that Run feeds, and the clock
// of the leader.
type node struct {
	log    *wal.Log
	sm     *machine
	run    *run
	leader *clock.Leader
	closed bool
}

// startNode opens the WAL on disk, and replays the WAL into a new State
// Machine with the empty state. The State Machine of each start has its own
// directory, generation gen, because it starts from the empty state. When
// the State Machine has every committed entry, startNode starts the clock
// of the leader at the leader time of that state.
func startNode(t *testing.T, disk vfs.FS, base clock.Clock, gen int) *node {
	t.Helper()
	l, err := wal.Open(disk, walDir, wal.Options{})
	if err != nil {
		t.Fatalf("open the WAL: %v", err)
	}
	m, err := statemachine.Open(disk, fmt.Sprintf("state-%d", gen))
	if err != nil {
		t.Fatalf("open the state machine: %v", errors.Join(err, l.Close()))
	}
	n := &node{log: l, sm: &machine{m: m, changed: make(chan struct{})}}
	n.run = startRun(t.Context(), l, n.sm)
	// A test that fails before it closes the node closes it here.
	t.Cleanup(func() {
		if !n.closed {
			if err := n.shutdown(); err != nil {
				t.Errorf("close the node at the end of the test: %v", err)
			}
		}
	})
	n.sm.wait(t, n.run, l.CommittedLSN())
	n.leader = clock.NewLeader(base, n.sm.leaderTime())
	return n
}

// appendEntry makes the entry of the operation i with the time of the
// leader, appends it, and waits until the State Machine applied it. The
// State Machine refuses an entry whose leader time goes back. appendEntry
// returns the leader time of the entry.
func (n *node) appendEntry(t *testing.T, i int) time.Time {
	t.Helper()
	at := n.leader.Now()
	data, err := statemachine.EncodeEntry(statemachine.Entry{
		LeaderTime: at,
		Effects:    []statemachine.Effect{statemachine.TablePut{Key: []byte("k"), Value: fmt.Appendf(nil, "op %d", i)}},
	})
	if err != nil {
		t.Fatalf("encode the entry of operation %d: %v", i, err)
	}
	lsn, err := n.log.Append(t.Context(), data)
	if err != nil {
		t.Fatalf("append the entry of operation %d: %v", i, err)
	}
	if err := n.log.WaitCommitted(t.Context(), lsn); err != nil {
		t.Fatalf("wait for the commit of the entry at LSN %d: %v", lsn, err)
	}
	n.sm.wait(t, n.run, lsn)
	return at
}

// close stops Run, and closes the State Machine and the WAL. It fails the
// test unless Run stopped because its context ended.
func (n *node) close(t *testing.T) {
	t.Helper()
	if err := n.shutdown(); err != nil {
		t.Fatalf("close the node: %v", err)
	}
}

// shutdown stops Run, and closes the State Machine and the WAL. It returns
// the error of Run unless Run stopped because its context ended.
func (n *node) shutdown() error {
	n.closed = true
	var errs []error
	if err := n.run.stop(); !errors.Is(err, context.Canceled) {
		errs = append(errs, fmt.Errorf("Run returned %w after its context ended, want the error of the context", err))
	}
	if err := n.sm.m.Close(); err != nil {
		errs = append(errs, fmt.Errorf("close the state machine: %w", err))
	}
	if err := n.log.Close(); err != nil {
		errs = append(errs, fmt.Errorf("close the WAL: %w", err))
	}
	return errors.Join(errs...)
}

// machine passes the calls of the Log Layer to a Machine under a lock, and
// records the leader time of each entry that the Machine applied. So the
// test reads the Machine while Run runs.
type machine struct {
	m *statemachine.Machine

	mu sync.Mutex
	// times are the leader times of the applied entries, in LSN order.
	times []time.Time
	// changed is closed, and replaced, when the Machine applies an entry.
	changed chan struct{}
}

func (s *machine) AppliedLSN() statemachine.LSN {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.AppliedLSN()
}

func (s *machine) Restore(snap statemachine.Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.Restore(snap)
}

func (s *machine) Apply(lsn statemachine.LSN, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.m.Apply(lsn, data); err != nil {
		return err
	}
	s.times = append(s.times, s.m.LeaderTime())
	close(s.changed)
	s.changed = make(chan struct{})
	return nil
}

// leaderTime returns the leader time of the state of the Machine.
func (s *machine) leaderTime() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.LeaderTime()
}

// leaderTimes returns the leader times of the applied entries, in LSN order.
func (s *machine) leaderTimes() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.times...)
}

// wait waits until the Machine applied the entries up to lsn. It fails the
// test when Run returns first, or after waitLimit.
func (s *machine) wait(t *testing.T, r *run, lsn statemachine.LSN) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	for {
		s.mu.Lock()
		got, changed := s.m.AppliedLSN(), s.changed
		s.mu.Unlock()
		if got >= lsn {
			return
		}
		select {
		case <-changed:
		case <-r.done:
			t.Fatalf("Run returned %v before the state machine applied the entry at LSN %d; it applied the entries up to LSN %d", r.err, lsn, got)
		case <-ctx.Done():
			t.Fatalf("the state machine applied the entries up to LSN %d after %s, want up to LSN %d", got, waitLimit, lsn)
		}
	}
}

// run is one call of Run in its own goroutine.
type run struct {
	done chan struct{}
	err  error
	stop func() error
}

// startRun calls l.Run(ctx, sm) in a new goroutine. stop ends it, and
// returns the error of Run.
func startRun(ctx context.Context, l loglayer.Log, sm loglayer.StateMachine) *run {
	ctx, cancel := context.WithCancel(ctx)
	r := &run{done: make(chan struct{})}
	go func() {
		defer close(r.done)
		r.err = l.Run(ctx, sm)
	}()
	r.stop = sync.OnceValue(func() error {
		cancel()
		<-r.done
		return r.err
	})
	return r
}
