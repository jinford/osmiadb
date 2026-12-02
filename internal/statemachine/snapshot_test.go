package statemachine_test

import (
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/vfs"
)

// snapshot returns the snapshot of m.
func snapshot(t *testing.T, m *statemachine.Machine) logentry.Snapshot {
	t.Helper()
	s, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	return s
}

// restore restores s into m, and fails the test on an error.
func restore(t *testing.T, m *statemachine.Machine, s logentry.Snapshot) {
	t.Helper()
	if err := m.Restore(s); err != nil {
		t.Fatalf("Restore at LSN %d: %v", s.LSN, err)
	}
}

// TestRestoreBuildsTheStateOfTheSnapshot writes a snapshot after each entry
// of the history, and restores it into a Machine that has another state. The
// restored Machine has the digest, the LSN, and the leader time of the
// Machine that wrote the snapshot, and the entries after the snapshot build
// the same state on both.
func TestRestoreBuildsTheStateOfTheSnapshot(t *testing.T) {
	for k := range len(history) + 1 {
		m := build(t, history[:k]...)
		s := snapshot(t, m)
		if s.LSN != logentry.LSN(k) {
			t.Fatalf("the snapshot after %d entries is at LSN %d", k, s.LSN)
		}
		other := build(t,
			entry{at: t0, mutations: []logentry.Mutation{put("a", "other"), put("z", "other"), emit(1, 0, "o0", "o1", "o2"), emit(7, 0, "o")}},
			entry{at: t0.Add(time.Hour)},
		)
		restore(t, other, s)
		if got, want := digest(t, other), digest(t, m); got != want {
			t.Errorf("after %d entries: the restored state has the digest %s, want %s", k, got, want)
		}
		if other.AppliedLSN() != m.AppliedLSN() || !other.LeaderTime().Equal(m.LeaderTime()) {
			t.Errorf("after %d entries: the restored state is at LSN %d with the leader time %s, want LSN %d and %s", k, other.AppliedLSN(), other.LeaderTime(), m.AppliedLSN(), m.LeaderTime())
		}
		applyAll(t, other, history[k:]...)
		if got, want := digest(t, other), digest(t, build(t, history...)); got != want {
			t.Errorf("after %d entries: the entries after the snapshot build the digest %s, want %s", k, got, want)
		}
	}
}

// TestSnapshotDoesNotChangeTheState checks that Snapshot leaves the state of
// the Machine that writes it as it was, and that two snapshots of the same
// state have the same data.
func TestSnapshotDoesNotChangeTheState(t *testing.T) {
	m := build(t, history...)
	want := digest(t, m)
	first := snapshot(t, m)
	if got := digest(t, m); got != want {
		t.Errorf("Snapshot changed the digest from %s to %s", want, got)
	}
	if second := snapshot(t, m); string(second.Data) != string(first.Data) {
		t.Error("two snapshots of the same state have different data")
	}
	if got := snapshot(t, build(t, history...)); string(got.Data) != string(first.Data) {
		t.Error("the snapshots of the same state in two Machines have different data")
	}
}

// TestRestoreRefusesDataThatIsNotASnapshot restores data that Snapshot does
// not write. Restore fails, and the Machine keeps its state and applies the
// next entry.
func TestRestoreRefusesDataThatIsNotASnapshot(t *testing.T) {
	cases := []struct {
		name      string
		mutations []logentry.Mutation
		data      []byte
	}{
		{name: "data that is not an entry", data: []byte{0xff}},
		{name: "a delete", mutations: []logentry.Mutation{put("a", "1"), del("b")}},
		{name: "a key before the key before it", mutations: []logentry.Mutation{put("b", "1"), put("a", "1")}},
		{name: "a key twice", mutations: []logentry.Mutation{put("a", "1"), put("a", "2")}},
		{name: "an append after position 0", mutations: []logentry.Mutation{emit(1, 1, "x")}},
		{name: "an append with no event", mutations: []logentry.Mutation{emit(1, 0)}},
		{name: "a stream before the stream before it", mutations: []logentry.Mutation{emit(2, 0, "x"), emit(1, 0, "y")}},
		{name: "a stream twice", mutations: []logentry.Mutation{emit(1, 0, "x"), emit(1, 0, "y")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data := c.data
			if data == nil {
				data = mustEncode(t, logentry.Entry{LeaderTime: t0, Mutations: c.mutations})
			}
			m := build(t, history[:2]...)
			want := digest(t, m)
			if err := m.Restore(logentry.Snapshot{LSN: 5, Data: data}); err == nil {
				t.Fatal("Restore succeeded, want an error")
			}
			if got := digest(t, m); got != want || m.AppliedLSN() != 2 {
				t.Errorf("after the failed Restore, the state digest is %s at LSN %d, want %s at LSN 2", got, m.AppliedLSN(), want)
			}
			applyAll(t, m, history[2])
		})
	}
}

// TestRestoredStateIsDurable restores a snapshot into a Machine on a
// directory, and opens the directory again. The Machine starts at the
// snapshot.
func TestRestoredStateIsDurable(t *testing.T) {
	s := snapshot(t, build(t, history[:4]...))
	fsys := vfs.NewMem()
	m, err := statemachine.Open(fsys, "state", statemachine.Options{Clock: clock.Real{}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	applyAll(t, m, entry{at: t0, mutations: []logentry.Mutation{put("gone", "1"), emit(9, 0, "gone")}})
	restore(t, m, s)
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	again, err := statemachine.Open(fsys, "state", statemachine.Options{Clock: clock.Real{}})
	if err != nil {
		t.Fatalf("Open again: %v", err)
	}
	t.Cleanup(func() {
		if err := again.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if got, want := digest(t, again), digest(t, build(t, history[:4]...)); got != want || again.AppliedLSN() != 4 {
		t.Errorf("after Open, the state digest is %s at LSN %d, want %s at LSN 4", got, again.AppliedLSN(), want)
	}
}

// TestSnapshotWaitsForTheWritesThatTheTableLayerHeld starts a Machine at an
// LSN before the applied record of the Table / State layer. Until the
// Machine applies the entries up to the record, the layer holds writes of
// later entries, so Snapshot fails. The applied record does not go back
// meanwhile, and Snapshot succeeds after the record.
func TestSnapshotWaitsForTheWritesThatTheTableLayerHeld(t *testing.T) {
	fsys := vfs.NewMem()
	m := openLayers(t, fsys, smallSegments).start(t, statemachine.Start{})
	applyAll(t, m, history...)
	lengths := map[uint64]uint64{}
	for _, e := range history[:2] {
		lengths = streamLengths(e, lengths)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	l := openLayers(t, fsys, smallSegments)
	for _, id := range l.streams.Streams() {
		if err := l.streams.Truncate(id, lengths[id]); err != nil {
			t.Fatalf("Truncate stream %d: %v", id, err)
		}
	}
	m = l.start(t, statemachine.Start{LSN: 2, LeaderTime: history[1].at})
	for i := 2; i < len(history); i++ {
		if !m.Replaying() {
			t.Errorf("Replaying at LSN %d = false, want true while the table / state layer holds the writes up to LSN %d", m.AppliedLSN(), len(history))
		}
		if _, err := m.Snapshot(); err == nil {
			t.Fatalf("Snapshot at LSN %d succeeded on a table / state layer with the writes up to LSN %d, want an error", m.AppliedLSN(), len(history))
		}
		applyAll(t, m, history[i])
		if got := appliedLSN(t, l.tables); got != logentry.LSN(len(history)) {
			t.Errorf("after LSN %d, the applied record names LSN %d, want LSN %d", m.AppliedLSN(), got, len(history))
		}
	}
	if m.Replaying() {
		t.Errorf("Replaying at LSN %d = true, want false after the applied record", m.AppliedLSN())
	}
	s := snapshot(t, m)
	if got, want := s.Data, snapshot(t, build(t, history...)).Data; string(got) != string(want) {
		t.Error("the snapshot after the second apply is not the snapshot of the state that the entries build")
	}
}
