// Package recovery holds the tests of recovery on the WAL and the State
// Machine together: a restart of the State Machine from its checkpoint, a
// new State Machine from the snapshot that the WAL keeps, and a crash at
// each boundary of a checkpoint. Each recovery must build the state digest of
// a replay of every committed entry from the empty state.
package recovery_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/loglayer/logtest"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/vfs"
)

// t0 is the leader time of the first entry.
var t0 = time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)

// entries returns n entries. They put and delete keys, delete a range of
// keys, append to three streams, and move the leader time, so that their
// state depends on their order. An entry that deletes the range writes a key
// in it again after the delete.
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
		if i%5 == 0 {
			effects = append(effects,
				statemachine.TableDeleteRange{Lower: []byte("k2"), Upper: []byte("k5")},
				statemachine.TablePut{Key: []byte("k3"), Value: fmt.Appendf(nil, "r%d", i)})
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

// restoring passes the calls of the Log Layer to its Machine, and records the
// snapshots that the Machine restores.
type restoring struct {
	*statemachine.Machine

	mu       sync.Mutex
	restored []statemachine.LSN
}

func (s *restoring) Restore(snap statemachine.Snapshot) error {
	if err := s.Machine.Restore(snap); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.restored = append(s.restored, snap.LSN)
	return nil
}

// runTo runs l on m until m has the entries up to target, and no entry after
// it. It returns the LSNs of the snapshots that m restored.
func runTo(t testing.TB, l loglayer.Log, m *statemachine.Machine, target statemachine.LSN) []statemachine.LSN {
	t.Helper()
	restored, err := tryRunTo(t.Context(), l, m, target)
	if err != nil {
		t.Fatal(err)
	}
	return restored
}

// tryRunTo is runTo that returns its error.
func tryRunTo(ctx context.Context, l loglayer.Log, m *statemachine.Machine, target statemachine.LSN) ([]statemachine.LSN, error) {
	s := &restoring{Machine: m}
	if err := logtest.RunTo(ctx, l, s, target); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restored, nil
}

// openMachine opens the Machine in dir on disk.
func openMachine(t testing.TB, disk vfs.FS, dir string) *statemachine.Machine {
	t.Helper()
	m, err := statemachine.Open(disk, dir, statemachine.Options{Clock: clock.Real{}})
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
