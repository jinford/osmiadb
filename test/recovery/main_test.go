// Package recovery holds the tests of recovery on the WAL and the State
// Machine together: a restart of the State Machine from its checkpoint, a
// new State Machine from the snapshot that the WAL keeps, and a crash at
// each boundary of a checkpoint. Each recovery must build the state digest of
// a replay of every committed entry from the empty state.
package recovery_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// waitLimit is the longest time that a test waits for the Log Layer.
const waitLimit = 30 * time.Second

// t0 is the leader time of the first entry.
var t0 = time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)

// entries returns n entries. They put and delete keys, append to three
// streams, and move the leader time, so that their state depends on their
// order.
func entries(t testing.TB, n int) [][]byte {
	t.Helper()
	lengths := map[statemachine.StreamID]uint64{}
	var out [][]byte
	for i := 1; i <= n; i++ {
		key := []byte(fmt.Sprintf("k%d", i%7))
		effects := []statemachine.Effect{statemachine.TablePut{Key: key, Value: fmt.Appendf(nil, "v%d", i)}}
		if i%3 == 0 {
			effects = append(effects, statemachine.TableDelete{Key: []byte(fmt.Sprintf("k%d", (i+2)%7))})
		}
		if i%2 == 1 {
			s := statemachine.StreamID(1 + i%3)
			events := [][]byte{fmt.Appendf(nil, "e%d.0", i), fmt.Appendf(nil, "e%d.1", i)}
			effects = append(effects, statemachine.StreamAppend{Stream: s, Position: lengths[s], Events: events})
			lengths[s] += uint64(len(events))
		}
		data, err := statemachine.EncodeEntry(statemachine.Entry{LeaderTime: t0.Add(time.Duration(i/2) * time.Millisecond), Effects: effects})
		if err != nil {
			t.Fatalf("EncodeEntry: %v", err)
		}
		out = append(out, data)
	}
	return out
}

// appendCommitted appends the entries to l, and waits until each one is
// committed.
func appendCommitted(t testing.TB, l loglayer.Log, entries ...[]byte) {
	t.Helper()
	for _, data := range entries {
		lsn, err := l.Append(t.Context(), data)
		if err != nil {
			t.Fatalf("Append: %v", err)
		}
		if err := l.WaitCommitted(t.Context(), lsn); err != nil {
			t.Fatalf("WaitCommitted(%d): %v", lsn, err)
		}
	}
}

// errPastTarget is the error of tracked for an entry after its target.
var errPastTarget = errors.New("the entry is after the target of the run")

// tracked is a Machine that the Log Layer runs. It records the snapshots
// that it restores, stops the run when it reaches its target LSN, and refuses
// the entries after the target.
type tracked struct {
	m *statemachine.Machine
	// stop ends the context of the run.
	stop func()

	mu       sync.Mutex
	target   statemachine.LSN
	reached  bool
	restored []statemachine.LSN
}

func (s *tracked) AppliedLSN() statemachine.LSN { return s.m.AppliedLSN() }

func (s *tracked) Restore(snap statemachine.Snapshot) error {
	if err := s.m.Restore(snap); err != nil {
		return err
	}
	s.mu.Lock()
	s.restored = append(s.restored, snap.LSN)
	s.mu.Unlock()
	s.check()
	return nil
}

func (s *tracked) Apply(lsn statemachine.LSN, data []byte) error {
	if lsn > s.target {
		return errPastTarget
	}
	if err := s.m.Apply(lsn, data); err != nil {
		return err
	}
	s.check()
	return nil
}

// check records that the Machine reached the target, and stops the run.
func (s *tracked) check() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.reached && s.m.AppliedLSN() >= s.target {
		s.reached = true
		s.stop()
	}
}

// runTo runs l on m until m has the entries up to target, and returns the
// LSNs of the snapshots that m restored.
func runTo(t testing.TB, l loglayer.Log, m *statemachine.Machine, target statemachine.LSN) []statemachine.LSN {
	t.Helper()
	restored, err := tryRunTo(t.Context(), l, m, target)
	if err != nil {
		t.Fatal(err)
	}
	return restored
}

// tryRunTo is runTo that returns its error.
//
// It decides only after Run returned. Run can pass the entry after the target
// before it sees the end of its context, and then it returns errPastTarget.
// Whether the Machine reached the target tells that case from a Run that
// stopped too early.
func tryRunTo(ctx context.Context, l loglayer.Log, m *statemachine.Machine, target statemachine.LSN) ([]statemachine.LSN, error) {
	if m.AppliedLSN() >= target {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, waitLimit)
	defer cancel()
	s := &tracked{m: m, stop: cancel, target: target}
	err := l.Run(ctx, s)
	s.mu.Lock()
	reached, restored := s.reached, s.restored
	s.mu.Unlock()
	if !reached {
		return nil, fmt.Errorf("Run returned before the state machine reached LSN %d; it has the entries up to LSN %d: %w", target, m.AppliedLSN(), err)
	}
	if !errors.Is(err, context.Canceled) && !errors.Is(err, errPastTarget) {
		return nil, fmt.Errorf("Run returned after the state machine reached LSN %d: %w", target, err)
	}
	return restored, nil
}

// openMachine opens the Machine in dir on disk.
func openMachine(t testing.TB, disk vfs.FS, dir string) *statemachine.Machine {
	t.Helper()
	m, err := statemachine.Open(disk, dir)
	if err != nil {
		t.Fatalf("Open the state machine in %s: %v", dir, err)
	}
	return m
}

// closeMachine closes m, and fails the test on an error.
func closeMachine(t testing.TB, m *statemachine.Machine) {
	t.Helper()
	if err := m.Close(); err != nil {
		t.Fatalf("Close the state machine: %v", err)
	}
}

// digestOf returns the state digest of m.
func digestOf(t testing.TB, m *statemachine.Machine) statemachine.Digest {
	t.Helper()
	d, err := m.Digest()
	if err != nil {
		t.Fatalf("Digest: %v", err)
	}
	return d
}
