// Package recovery holds the tests of recovery on the WAL and the State
// Machine together: a restart of the State Machine from its checkpoint, and a
// crash at each write and each sync of a node that makes checkpoints. Each
// recovery must start every store at one LSN, and build the state digest of
// a replay of every committed entry from the empty state.
package recovery_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/environment/clock"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/journal"
	"github.com/osmiadb/osmia/internal/journal/journaltest"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/statemachine"
)

// t0 is the leader time of the first entry.
var t0 = time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)

// entries returns n entries. They put and delete keys, delete a range of
// keys, append to three streams, and move the leader time, so that their
// state depends on their order. An entry that deletes the range writes a key
// in it again after the delete.
func entries(t testing.TB, n int) [][]byte {
	t.Helper()
	lengths := map[logentry.StreamID]uint64{}
	var out [][]byte
	for i := 1; i <= n; i++ {
		key := []byte(fmt.Sprintf("k%d", i%7))
		mutations := []logentry.Mutation{logentry.TablePut{Key: key, Value: fmt.Appendf(nil, "v%d", i)}}
		if i%3 == 0 {
			mutations = append(mutations, logentry.TableDelete{Key: []byte(fmt.Sprintf("k%d", (i+2)%7))})
		}
		if i%5 == 0 {
			mutations = append(mutations,
				logentry.TableDeleteRange{Lower: []byte("k2"), Upper: []byte("k5")},
				logentry.TablePut{Key: []byte("k3"), Value: fmt.Appendf(nil, "r%d", i)})
		}
		if i%2 == 1 {
			s := logentry.StreamID(1 + i%3)
			events := [][]byte{fmt.Appendf(nil, "e%d.0", i), fmt.Appendf(nil, "e%d.1", i)}
			mutations = append(mutations, logentry.StreamAppend{Stream: s, Position: lengths[s], Events: events})
			lengths[s] += uint64(len(events))
		}
		data, err := logentry.EncodeEntry(logentry.Entry{LeaderTime: t0.Add(time.Duration(i/2) * time.Millisecond), Mutations: mutations})
		if err != nil {
			t.Fatalf("EncodeEntry: %v", err)
		}
		out = append(out, data)
	}
	return out
}

// appendCommitted appends the entries to l, and waits until each one is
// committed.
func appendCommitted(t testing.TB, l journal.Log, entries ...[]byte) {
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

// runTo runs l on m until m has the entries up to target, and no entry after
// it.
func runTo(t testing.TB, l journal.Log, m *statemachine.Machine, target logentry.LSN) {
	t.Helper()
	if err := tryRunTo(t.Context(), l, m, target); err != nil {
		t.Fatal(err)
	}
}

// tryRunTo is runTo that returns its error.
func tryRunTo(ctx context.Context, l journal.Log, m *statemachine.Machine, target logentry.LSN) error {
	return journaltest.RunTo(ctx, l, m, target)
}

// openMachine opens the Machine in dir on disk.
func openMachine(t testing.TB, disk vfs.FS, dir string) *statemachine.Machine {
	t.Helper()
	m, err := statemachine.Open(disk, dir, statemachine.Options{Tables: kv.Options{Clock: clock.Real{}}})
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
