package statemachine

import (
	"bytes"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/vfs"
)

// stateItem is one item of the state of a Machine: a part that a snapshot
// holds and that the state digest hashes.
type stateItem struct {
	name string
	// field is the field of Machine that holds the item.
	field string
	// read returns the item in m, as a value that reflect.DeepEqual compares.
	read func(t *testing.T, m *Machine) any
	// change changes the item in m, and no other item.
	change func(t *testing.T, m *Machine)
}

// stateItems are the items of the state. A field of Machine that holds a part
// of the state has one or more items here.
var stateItems = []stateItem{
	{
		name:   "the applied LSN",
		field:  "applied",
		read:   func(_ *testing.T, m *Machine) any { return m.applied },
		change: func(_ *testing.T, m *Machine) { m.applied++ },
	},
	{
		name:   "the leader time",
		field:  "leaderTime",
		read:   func(_ *testing.T, m *Machine) any { return m.leaderTime.UnixNano() },
		change: func(_ *testing.T, m *Machine) { m.leaderTime = m.leaderTime.Add(time.Nanosecond) },
	},
	{
		name:   "a key of the Table / State layer",
		field:  "tables",
		read:   readTables,
		change: func(t *testing.T, m *Machine) { writeTable(t, m, "b", "1") },
	},
	{
		name:   "a value of the Table / State layer",
		field:  "tables",
		read:   readTables,
		change: func(t *testing.T, m *Machine) { writeTable(t, m, "a", "2") },
	},
	{
		name:   "a stream of the Stream layer",
		field:  "streams",
		read:   readStreams,
		change: func(t *testing.T, m *Machine) { appendEvents(t, m, 8, 0, "e") },
	},
	{
		name:   "the number of events of a stream",
		field:  "streams",
		read:   readStreams,
		change: func(t *testing.T, m *Machine) { appendEvents(t, m, 3, m.streams.Len(3), "e") },
	},
	{
		name:  "an event of a stream",
		field: "streams",
		read:  readStreams,
		change: func(t *testing.T, m *Machine) {
			n := m.streams.Len(3)
			if err := m.streams.Truncate(3, n-1); err != nil {
				t.Fatalf("Truncate: %v", err)
			}
			appendEvents(t, m, 3, n-1, "f")
		},
	},
}

// notState holds each field of Machine that is not a part of the state, and
// why.
var notState = map[string]string{
	"written": "the Table / State layer can hold the writes of entries after the applied LSN; the applied LSN is the state",
	"views":   "the Views read the Table / State layer, which is an item of the state",
	"fsys":    "the disk of the checkpoint file",
	"dir":     "the directory of the checkpoint file",
	"failed":  "a Machine with a failed write has no digest and no snapshot",
	"closed":  "a closed Machine has no state to read",
}

// TestEachFieldOfAMachineIsAnItemOfTheStateOrNot fails when a field of
// Machine is neither an item of the state nor in notState. A new field of the
// state then fails the test until the test has an item for it, and so until
// the test checks that the digest and the snapshot hold it.
func TestEachFieldOfAMachineIsAnItemOfTheStateOrNot(t *testing.T) {
	items := map[string]bool{}
	for _, item := range stateItems {
		items[item.field] = true
	}
	fields := map[string]bool{}
	for f := range reflect.TypeFor[Machine]().Fields() {
		fields[f.Name] = true
		if items[f.Name] == (notState[f.Name] != "") {
			t.Errorf("the field %s of Machine is an item of the state and also not a part of it, or neither; add an item of the state for it, or say in notState why it is not a part of the state", f.Name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(items)) {
		if !fields[name] {
			t.Errorf("an item of the state names the field %s, which Machine does not have", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(notState)) {
		if !fields[name] {
			t.Errorf("notState names the field %s, which Machine does not have", name)
		}
	}
}

// TestEachItemOfTheStateIsInTheDigestAndTheSnapshot builds a state in which
// every item has a value. It changes one item at a time. The digest must
// change, and a snapshot restored into another Machine must keep the item.
func TestEachItemOfTheStateIsInTheDigestAndTheSnapshot(t *testing.T) {
	base := stateDigest(t, fullState(t))
	for _, item := range stateItems {
		t.Run(item.name, func(t *testing.T) {
			m := fullState(t)
			item.change(t, m)
			d := stateDigest(t, m)
			if d == base {
				t.Errorf("a change of %s does not change the state digest", item.name)
			}
			s, err := m.Snapshot()
			if err != nil {
				t.Fatalf("Snapshot: %v", err)
			}
			r := openState(t)
			if err := r.Restore(s); err != nil {
				t.Fatalf("Restore: %v", err)
			}
			if got, want := item.read(t, r), item.read(t, m); !reflect.DeepEqual(got, want) {
				t.Errorf("after a snapshot and a restore, %s is %v, want %v", item.name, got, want)
			}
			if got := stateDigest(t, r); got != d {
				t.Errorf("after a snapshot and a restore, the state digest is %s, want %s", got, d)
			}
		})
	}
}

// fullState returns a Machine in which every item of the state has a value
// that is not the zero value. It fails the test when an item has the zero
// value, so that each change of an item changes a value that is there.
func fullState(t *testing.T) *Machine {
	t.Helper()
	m := openState(t)
	data, err := logentry.EncodeEntry(logentry.Entry{
		LeaderTime: time.Date(2026, 12, 1, 9, 0, 0, 5, time.UTC),
		Mutations: []logentry.Mutation{
			logentry.TablePut{Key: []byte("a"), Value: []byte("1")},
			logentry.StreamAppend{Stream: 3, Position: 0, Events: [][]byte{[]byte("e0"), []byte("e1")}},
		},
	})
	if err != nil {
		t.Fatalf("EncodeEntry: %v", err)
	}
	if err := m.Apply(1, data); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for _, item := range stateItems {
		if v := reflect.ValueOf(item.read(t, m)); v.IsZero() || v.Kind() == reflect.Slice && v.Len() == 0 {
			t.Fatalf("%s has the zero value in the full state; give it a value", item.name)
		}
	}
	return m
}

// openState returns a Machine on new empty layers in memory. It closes the
// Machine at the end of the test.
func openState(t *testing.T) *Machine {
	t.Helper()
	m, err := Open(vfs.NewMem(), "state", Options{Clock: clock.Real{}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return m
}

func stateDigest(t *testing.T, m *Machine) Digest {
	t.Helper()
	d, err := m.Digest()
	if err != nil {
		t.Fatalf("Digest: %v", err)
	}
	return d
}

// readTables returns each key and value of the Table / State layer, in the
// order of the keys.
func readTables(t *testing.T, m *Machine) any {
	t.Helper()
	var out [][2]string
	err := m.tables.Scan(nil, nil, func(key, value []byte) error {
		out = append(out, [2]string{string(key), string(value)})
		return nil
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	return out
}

// readStreams returns the events of each stream of the Stream layer.
func readStreams(t *testing.T, m *Machine) any {
	t.Helper()
	out := map[uint64][]string{}
	for _, id := range m.streams.Streams() {
		events := []string{}
		if err := m.streams.Scan(id, func(event []byte) error {
			events = append(events, string(bytes.Clone(event)))
			return nil
		}); err != nil {
			t.Fatalf("Scan the stream %d: %v", id, err)
		}
		out[id] = events
	}
	return out
}

// writeTable sets the key to the value in the Table / State layer of m.
func writeTable(t *testing.T, m *Machine, key, value string) {
	t.Helper()
	var b kv.Batch
	b.Set([]byte(key), []byte(value))
	if err := m.tables.Write(&b); err != nil {
		t.Fatalf("Write: %v", err)
	}
}

// appendEvents appends events to the stream id of m at position.
func appendEvents(t *testing.T, m *Machine, id, position uint64, events ...string) {
	t.Helper()
	var evs [][]byte
	for _, e := range events {
		evs = append(evs, []byte(e))
	}
	if err := m.streams.Append(id, position, slices.Clip(evs)); err != nil {
		t.Fatalf("Append: %v", err)
	}
}
