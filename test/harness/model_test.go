package harness_test

import (
	"maps"
	"testing"

	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/test/harness"
)

// goodModel returns the content of the layers of goodRecord, written by
// hand: the keys, the end of each stream, and the events.
func goodModel() harness.Model {
	return harness.Model{
		Tables: map[string]string{
			"k1":                    "e",
			harness.StreamEndKey(1): harness.StreamEndValue(3),
			harness.StreamEndKey(2): harness.StreamEndValue(1),
		},
		Streams: map[logentry.StreamID][]string{1: {"a.e0", "a.e1", "c.e0"}, 2: {"e.e0"}},
	}
}

func TestModelOfAppliesTheCommittedEntriesWithoutAStateMachine(t *testing.T) {
	r := goodRecord(t)
	got, err := harness.ModelOf(r.commits, 3)
	if err != nil {
		t.Fatalf("ModelOf: %v", err)
	}
	if vs := harness.CheckModel(r.commits, r.state(t), got); len(vs) > 0 {
		t.Errorf("the model of the commits is not the model of the layers: %v", vs)
	}
	before, err := harness.ModelOf(r.commits, 1)
	if err != nil {
		t.Fatalf("ModelOf up to LSN 1: %v", err)
	}
	if len(before.Tables) != 2 || before.Tables["k1"] != "a" || before.Tables[harness.StreamEndKey(1)] != harness.StreamEndValue(2) || len(before.Streams[1]) != 2 {
		t.Errorf("ModelOf up to LSN 1 = %v, want only the mutations of the entry at LSN 1", before)
	}
}

// rangeRecord returns a record whose second entry deletes the keys from k2
// up to k5, and then puts k3 again.
func rangeRecord(t *testing.T) *record {
	t.Helper()
	r := newRecord(t)
	r.commit(t, logentry.Entry{LeaderTime: at(0), Mutations: []logentry.Mutation{put("k1", "a"), put("k2", "a"), put("k3", "a"), put("k5", "a")}})
	r.commit(t, logentry.Entry{LeaderTime: at(1), Mutations: []logentry.Mutation{logentry.TableDeleteRange{Lower: []byte("k2"), Upper: []byte("k5")}, put("k3", "b")}})
	return r
}

func TestModelOfAppliesARangeDelete(t *testing.T) {
	r := rangeRecord(t)
	got, err := harness.ModelOf(r.commits, 2)
	if err != nil {
		t.Fatalf("ModelOf: %v", err)
	}
	want := map[string]string{"k1": "a", "k3": "b", "k5": "a"}
	if !maps.Equal(got.Tables, want) {
		t.Errorf("ModelOf = %v, want the tables %v", got.Tables, want)
	}
	if vs := harness.CheckModel(r.commits, r.state(t), got); len(vs) > 0 {
		t.Errorf("CheckModel found violations in the layers of the committed entries: %v", vs)
	}
}

func TestCheckModelReportsAKeyThatARangeDeleteLeaves(t *testing.T) {
	r := rangeRecord(t)
	m := harness.Model{Tables: map[string]string{"k1": "a", "k2": "a", "k3": "b", "k5": "a"}, Streams: map[logentry.StreamID][]string{}}
	wantViolations(t, harness.CheckModel(r.commits, r.state(t), m), `a value at key "k2"`, "TX-2")
}

func TestCheckModelPassesTheLayersOfTheCommittedEntries(t *testing.T) {
	r := goodRecord(t)
	if vs := harness.CheckModel(r.commits, r.state(t), goodModel()); len(vs) > 0 {
		t.Errorf("CheckModel found violations in the layers of the committed entries: %v", vs)
	}
}

func TestCheckModelReportsLayersThatDoNotHoldTheCommittedEntries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		change   func(m *harness.Model)
		contains string
	}{
		{"another value", func(m *harness.Model) { m.Tables["k1"] = "ee" }, `value of 2 bytes at key "k1"`},
		{"a lost key", func(m *harness.Model) { delete(m.Tables, "k1") }, `no value at key "k1"`},
		{"a deleted key that is still there", func(m *harness.Model) { m.Tables["k2"] = "b" }, `a value at key "k2"`},
		{"a lost event", func(m *harness.Model) { m.Streams[1] = m.Streams[1][:2] }, "stream 1 of the stream layer has 2 events"},
		{"another event", func(m *harness.Model) { m.Streams[2] = []string{"x"} }, "the event at position 0 of stream 2"},
		{"a stream of no committed entry", func(m *harness.Model) { m.Streams[3] = []string{"x"} }, "stream 3 of the stream layer has 1 events"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := goodRecord(t)
			m := goodModel()
			tc.change(&m)
			wantViolations(t, harness.CheckModel(r.commits, r.state(t), m), tc.contains, "TX-2")
		})
	}
}

func TestCheckModelReportsCommitsThatBuildNoModel(t *testing.T) {
	for _, tc := range []struct {
		name     string
		commits  func(t *testing.T) []harness.Commit
		contains string
	}{
		{"commits that do not reach the state", func(t *testing.T) []harness.Commit {
			return goodRecord(t).commits[:2]
		}, "the committed entries reach LSN 2"},
		{"bytes that are not an entry", func(t *testing.T) []harness.Commit {
			cs := goodRecord(t).commits
			cs[1].Data = []byte{0xff, 0xff, 0xff}
			return cs
		}, "build no model"},
		{"an append that does not start at the end of its stream", func(t *testing.T) []harness.Commit {
			return []harness.Commit{
				{LSN: 1, Data: encode(t, entryA)},
				{LSN: 2, Data: encode(t, logentry.Entry{LeaderTime: at(1), Mutations: []logentry.Mutation{emit(1, 1, "x")}})},
				{LSN: 3, Data: encode(t, entryE)},
			}
		}, "appends to stream 1 at position 1, and the stream has 2 events"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := goodRecord(t)
			wantViolations(t, harness.CheckModel(tc.commits(t), r.state(t), goodModel()), tc.contains, "TX-2")
		})
	}
}
