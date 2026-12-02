package statemachine_test

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/gen/internalv1"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/vfs"
)

// history is a list of committed entries in LSN order. Later entries replace
// and remove the values of earlier ones, and append to the same streams, so
// that only the LSN order builds the state of the end. A range deletion
// removes keys that earlier entries wrote, and the same entry and a later one
// write keys in the range again.
var history = []entry{
	{at: t0, mutations: []logentry.Mutation{put("a", "1"), put("b", "1"), emit(1, 0, "e0", "e1")}},
	{at: t0.Add(time.Second), mutations: []logentry.Mutation{put("a", "2"), del("b"), emit(1, 2, "e2"), emit(2, 0, "f0")}},
	{at: t0.Add(time.Second), mutations: []logentry.Mutation{del("a"), put("b", "3"), put("c", "1"), emit(2, 1, "f1", "f2"), emit(1, 3, "e3")}},
	{at: t0.Add(2 * time.Second), mutations: []logentry.Mutation{put("a", "4"), put("a", "5"), emit(1, 4), emit(1, 4, "e4", "e5", "e6")}},
	{at: t0.Add(3 * time.Second), mutations: []logentry.Mutation{del("c"), del("never"), put("", "empty key"), emit(3, 0, "")}},
	{at: t0.Add(3 * time.Second), mutations: []logentry.Mutation{put("b", ""), emit(2, 3, "f3"), emit(3, 1, "g1")}},
	{at: t0.Add(4 * time.Second), mutations: []logentry.Mutation{put("c", "7"), delRange("a", "c"), put("a\x00", "7"), delRange("x", "y"), emit(1, 7, "e7")}},
	{at: t0.Add(4 * time.Second), mutations: []logentry.Mutation{put("b", "8"), delRange("", "a\x00"), put("a", "8")}},
}

// model is the state that a list of entries builds, applied in LSN order.
type model struct {
	tables  map[string]string
	streams map[uint64][]string
}

func newModel() *model {
	return &model{tables: map[string]string{}, streams: map[uint64][]string{}}
}

// apply applies the mutations of e to the model.
func (md *model) apply(e entry) {
	for _, eff := range e.mutations {
		switch eff := eff.(type) {
		case logentry.TablePut:
			md.tables[string(eff.Key)] = string(eff.Value)
		case logentry.TableDelete:
			delete(md.tables, string(eff.Key))
		case logentry.TableDeleteRange:
			maps.DeleteFunc(md.tables, func(k, _ string) bool {
				return k >= string(eff.Lower) && k < string(eff.Upper)
			})
		case logentry.StreamAppend:
			for _, ev := range eff.Events {
				md.streams[uint64(eff.Stream)] = append(md.streams[uint64(eff.Stream)], string(ev))
			}
		}
	}
}

// check fails the test when the layers do not hold the state of the model,
// and when the applied record of the Table / State layer does not name lsn.
func (md *model) check(t *testing.T, l layers, lsn logentry.LSN) {
	t.Helper()
	var keys []string
	if err := l.tables.Scan(nil, nil, func(key, value []byte) error {
		keys = append(keys, string(key))
		if want, ok := md.tables[string(key)]; !ok || want != string(value) {
			t.Errorf("after LSN %d, the table / state layer has %q at %q, want %q (present: %t)", lsn, value, key, want, ok)
		}
		return nil
	}); err != nil {
		t.Fatalf("Scan of the table / state layer: %v", err)
	}
	if want := slices.Sorted(maps.Keys(md.tables)); !slices.Equal(keys, want) {
		t.Errorf("after LSN %d, the table / state layer has the keys %q, want %q", lsn, keys, want)
	}
	if got := appliedLSN(t, l.tables); got != lsn {
		t.Errorf("after LSN %d, the applied record of the table / state layer names LSN %d", lsn, got)
	}

	if got, want := l.streams.Streams(), slices.Sorted(maps.Keys(md.streams)); !slices.Equal(got, want) {
		t.Errorf("after LSN %d, the stream layer has the streams %v, want %v", lsn, got, want)
	}
	for _, id := range slices.Sorted(maps.Keys(md.streams)) {
		want := md.streams[id]
		var got []string
		if err := l.streams.Scan(id, func(ev []byte) error {
			got = append(got, string(ev))
			return nil
		}); err != nil {
			t.Fatalf("Scan of stream %d: %v", id, err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("after LSN %d, stream %d has the events %q, want %q", lsn, id, got, want)
		}
	}
}

// appliedLSN returns the LSN that the applied record of tables names, or 0
// when it has none.
func appliedLSN(t *testing.T, tables kv.Store) logentry.LSN {
	t.Helper()
	record, err := tables.Applied()
	if err != nil {
		t.Fatalf("Applied: %v", err)
	}
	var msg internalv1.AppliedRecord
	if err := proto.Unmarshal(record, &msg); err != nil {
		t.Fatalf("the applied record %x is not valid: %v", record, err)
	}
	return logentry.LSN(msg.GetLsn())
}

// TestApplyWritesEachEntryToBothLayersInLSNOrder applies the committed
// entries one at a time, and reads the two layers after each one. Each
// entry adds its table changes to the Table / State layer and its events to
// the Stream layer, on top of the entries before it.
func TestApplyWritesEachEntryToBothLayersInLSNOrder(t *testing.T) {
	l := openLayers(t, vfs.NewMem(), smallSegments)
	m := l.start(t, statemachine.Start{})
	md := newModel()
	md.check(t, l, 0)
	for i, e := range history {
		lsn := logentry.LSN(i + 1)
		applyAll(t, m, e)
		md.apply(e)
		md.check(t, l, lsn)
	}
}

// TestApplyingEntriesASecondTimeLeavesTheSameDigest applies the entries
// after an LSN a second time, on layers that already hold their writes. The
// Table / State layer keeps the writes of every entry, and the Stream layer
// goes back to the events up to the LSN, as when the state starts again from
// a checkpoint at that LSN. The state digest after the second apply is the
// digest after the first one.
func TestApplyingEntriesASecondTimeLeavesTheSameDigest(t *testing.T) {
	for k := range history {
		t.Run(fmt.Sprintf("after LSN %d", k), func(t *testing.T) {
			fsys := vfs.NewMem()
			m := openLayers(t, fsys, smallSegments).start(t, statemachine.Start{})
			// starts[j] and lengths[j] are the start and the lengths of the
			// streams after the first j entries.
			starts := []statemachine.Start{{}}
			lengths := []map[uint64]uint64{{}}
			for _, e := range history {
				applyAll(t, m, e)
				starts = append(starts, statemachine.Start{LSN: m.AppliedLSN(), LeaderTime: m.LeaderTime()})
				lengths = append(lengths, streamLengths(e, lengths[len(lengths)-1]))
			}
			want := digest(t, m)
			if err := m.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			again := openLayers(t, fsys, smallSegments)
			for _, id := range again.streams.Streams() {
				if err := again.streams.Truncate(id, lengths[k][id]); err != nil {
					t.Fatalf("Truncate stream %d: %v", id, err)
				}
			}
			if got := appliedLSN(t, again.tables); got != logentry.LSN(len(history)) {
				t.Fatalf("the table / state layer has the writes up to LSN %d, want up to LSN %d", got, len(history))
			}
			m = again.start(t, starts[k])
			applyAll(t, m, history[k:]...)
			if got := digest(t, m); got != want {
				t.Errorf("the state digest after the second apply is %s, want %s", got, want)
			}
		})
	}
}

// streamLengths returns the number of events of each stream after e, from
// the lengths before e.
func streamLengths(e entry, before map[uint64]uint64) map[uint64]uint64 {
	after := maps.Clone(before)
	for _, eff := range e.mutations {
		if a, ok := eff.(logentry.StreamAppend); ok {
			after[uint64(a.Stream)] += uint64(len(a.Events))
		}
	}
	return after
}

// TestOpenStartsAgainAtTheCheckpointOfAClosedMachine closes a Machine, which
// makes a checkpoint, and opens a Machine on its directory. The second Machine
// starts at the last entry of the first, with its state, and applies the
// next entry.
func TestOpenStartsAgainAtTheCheckpointOfAClosedMachine(t *testing.T) {
	fsys := vfs.NewMem()
	first, err := statemachine.Open(fsys, "state", statemachine.Options{Clock: clock.Real{}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	applyAll(t, first, history[:3]...)
	want := digest(t, first)
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second, err := statemachine.Open(fsys, "state", statemachine.Options{Clock: clock.Real{}})
	if err != nil {
		t.Fatalf("Open again: %v", err)
	}
	t.Cleanup(func() {
		if err := second.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if second.AppliedLSN() != 3 || !second.LeaderTime().Equal(history[2].at) {
		t.Errorf("after Open, the state is at LSN %d with the leader time %s, want LSN 3 and %s", second.AppliedLSN(), second.LeaderTime(), history[2].at)
	}
	if got := digest(t, second); got != want {
		t.Errorf("the state digest after Open is %s, want %s", got, want)
	}
	applyAll(t, second, history[3:]...)
	if got, want := digest(t, second), digest(t, build(t, history...)); got != want {
		t.Errorf("the state digest after the next entries is %s, want %s", got, want)
	}
}

// TestNewRefusesATableLayerThatLostWrites starts a Machine at an LSN after
// the applied record of the Table / State layer. The layer lost the writes
// in between, so New fails, and reports corrupted data.
func TestNewRefusesATableLayerThatLostWrites(t *testing.T) {
	t.Run("the record names an earlier entry", func(t *testing.T) {
		fsys := vfs.NewMem()
		m := openLayers(t, fsys, smallSegments).start(t, statemachine.Start{})
		applyAll(t, m, history[:2]...)
		if err := m.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		l := openLayers(t, fsys, smallSegments)
		if _, err := statemachine.New(l.tables, l.streams, statemachine.Start{LSN: 3, LeaderTime: t0}); !errors.Is(err, statemachine.ErrDataCorrupted) {
			t.Fatalf("New at LSN 3 on a layer with the writes up to LSN 2 returned %v, want an error with %v", err, statemachine.ErrDataCorrupted)
		}
		closeLayers(t, l)
	})
	t.Run("no record", func(t *testing.T) {
		l := openLayers(t, vfs.NewMem(), smallSegments)
		if _, err := statemachine.New(l.tables, l.streams, statemachine.Start{LSN: 1, LeaderTime: t0}); !errors.Is(err, statemachine.ErrDataCorrupted) {
			t.Fatalf("New at LSN 1 on an empty layer returned %v, want an error with %v", err, statemachine.ErrDataCorrupted)
		}
		closeLayers(t, l)
	})
	t.Run("a record that is not valid", func(t *testing.T) {
		l := openLayers(t, vfs.NewMem(), smallSegments)
		var b kv.Batch
		b.SetApplied([]byte{0xff})
		if err := l.tables.Write(&b); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if _, err := statemachine.New(l.tables, l.streams, statemachine.Start{}); !errors.Is(err, statemachine.ErrDataCorrupted) {
			t.Fatalf("New on a layer whose applied record is not valid returned %v, want an error with %v", err, statemachine.ErrDataCorrupted)
		}
		closeLayers(t, l)
	})
}

// closeLayers closes the two layers of l.
func closeLayers(t *testing.T, l layers) {
	t.Helper()
	if err := l.streams.Close(); err != nil {
		t.Errorf("Close of the stream layer: %v", err)
	}
	if err := l.tables.Close(); err != nil {
		t.Errorf("Close of the table / state layer: %v", err)
	}
}
