package queryprocessor

import (
	"errors"
	"maps"
	"reflect"
	"testing"

	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/types"
)

// idleLeader returns a leader that runs nothing, with no transaction in
// progress: enough for begin, end, and Drain.
func idleLeader() *Leader { return &Leader{metrics: noMetrics{}, kinds: map[string]int{}} }

// startWith starts a leader on a new env, with the metrics m.
func startWith(t *testing.T, m Metrics) *Leader {
	t.Helper()
	e := newEnv(t, true)
	l, err := Start(t.Context(), Config{Log: e.log, Views: e.machine.Views(), Clock: &fixedClock{t0}, Metrics: m})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return l
}

// wantLimit checks that err is the error want with the metadata limit.
func wantLimit(t *testing.T, what string, err error, want reasons.Error, limit string) {
	t.Helper()
	e, ok := errors.AsType[*dberr.Error](err)
	if !ok || e.Reason() != want {
		t.Fatalf("%s = %v, want the error %s", what, err, want.Reason())
	}
	m, err := connectproto.UnmarshalErrorDetail(e.Wire("t").Details()[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := m.(*errdetails.ErrorInfo).GetMetadata(); !maps.Equal(got, map[string]string{"limit": limit}) {
		t.Errorf("%s has the metadata %v, want limit=%s", what, got, limit)
	}
}

// checkIDs checks that the result res has the rows of one INT64 each, with
// the values ids.
func checkIDs(t *testing.T, what string, res exec.Result, ids ...int64) {
	t.Helper()
	want := make([][]types.Value, len(ids))
	for i, id := range ids {
		want[i] = []types.Value{i64(id)}
	}
	if !reflect.DeepEqual(res.Rows, want) {
		t.Errorf("%s has the rows %v, want %v", what, res.Rows, want)
	}
}

// conflictOf names the failure err of a commit: "none", "conflict",
// "history limit", or the text of another error.
func conflictOf(err error) string {
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, errHistoryLimit):
		return "history limit"
	case errors.Is(err, errConflict):
		return "conflict"
	}
	return err.Error()
}

// TestTheTransactionsAndQueriesInProgressHaveALimit takes the transactions
// and the queries in progress to their limit with begin. ExecuteTx and Query
// then fail with SERVER_BUSY before they run, and the batch writes nothing.
// After one end, the next batch runs.
func TestTheTransactionsAndQueriesInProgressHaveALimit(t *testing.T) {
	m := newRecordedMetrics()
	l := startWith(t, m)
	batch(t, l, step("CREATE TABLE n (id INT64, PRIMARY KEY (id))"))
	kinds := []string{kindBatch, kindQuery}
	for i := range maxInProgress {
		if err := l.begin(kinds[i%2]); err != nil {
			t.Fatalf("begin %d of %d: %v", i+1, maxInProgress, err)
		}
	}
	want := map[string]int{kindBatch: maxInProgress / 2, kindQuery: maxInProgress / 2}
	if !maps.Equal(m.inProgress, want) {
		t.Errorf("the metrics have %v in progress at the limit, want %v", m.inProgress, want)
	}
	_, err := l.ExecuteTx(t.Context(), []Step{step("INSERT INTO n VALUES (1)")}, nil)
	wantLimit(t, "ExecuteTx at the limit", err, reasons.ServerBusy, "transactions_in_progress")
	err = l.Query(t.Context(), "SELECT * FROM n", nil, &queryRows{})
	wantLimit(t, "Query at the limit", err, reasons.ServerBusy, "transactions_in_progress")
	if !maps.Equal(m.inProgress, want) {
		t.Errorf("the metrics have %v in progress after the refusals, want %v", m.inProgress, want)
	}

	l.end(kindQuery)
	batch(t, l, step("INSERT INTO n VALUES (2)"))
	for i := range maxInProgress {
		if i != 1 {
			l.end(kinds[i%2])
		}
	}
	checkIDs(t, "n after the batches", query(t, l, "SELECT * FROM n"), 2)
	if want := map[string]int{kindBatch: 0, kindQuery: 0}; !maps.Equal(m.inProgress, want) {
		t.Errorf("the metrics have %v in progress at the end, want %v", m.inProgress, want)
	}
}

// TestTheHistoryKeepsItsSizeWithinItsLimit checks the size and the floors
// of a history with a limit of 10 bytes after each change. The limit drops
// the oldest entries while the size is over it. A snapshot before an entry
// that the limit dropped gets errHistoryLimit, and one before an entry that
// only drop dropped gets errConflict.
func TestTheHistoryKeepsItsSizeWithinItsLimit(t *testing.T) {
	h := history{max: 10}
	reads := newReadIndex([]Read{pointRead(0, []byte("\x01z"))})
	type state struct {
		size           int64
		floor, limited logentry.LSN
		entries        int
	}
	check := func(what string, want state) {
		t.Helper()
		if got := (state{h.size, h.floor, h.limited, len(h.entries)}); got != want {
			t.Errorf("after %s: %+v, want %+v", what, got, want)
		}
	}
	h.add(1, []string{"\x01a", "\x01b"}, nil)
	h.limit()
	check("4 bytes", state{size: 4, entries: 1})
	h.add(2, []string{"\x01cdefg"}, nil)
	h.limit()
	check("10 bytes, at the limit", state{size: 10, entries: 2})
	if got := conflictOf(h.conflicts(0, reads, nil)); got != "none" {
		t.Errorf("a snapshot before every entry at the limit gets %s, want none", got)
	}
	h.add(3, []string{"\x01g"}, nil)
	h.limit()
	check("12 bytes, over the limit", state{size: 8, floor: 1, limited: 1, entries: 2})
	if err := h.conflicts(0, reads, nil); conflictOf(err) != "history limit" || !errors.Is(err, errConflict) {
		t.Errorf("a snapshot before the entry that the limit dropped = %v, want errHistoryLimit, which is a conflict", err)
	}
	if got := conflictOf(h.conflicts(1, reads, nil)); got != "none" {
		t.Errorf("a snapshot at the entry that the limit dropped gets %s, want none", got)
	}
	h.drop(2)
	check("the drop at LSN 2", state{size: 2, floor: 2, limited: 1, entries: 1})
	if got := conflictOf(h.conflicts(1, reads, nil)); got != "conflict" {
		t.Errorf("a snapshot before the entry that the drop dropped gets %s, want conflict", got)
	}
	h.add(4, []string{"\x01hijklmnopq"}, nil)
	h.limit()
	check("an entry of 11 bytes", state{size: 0, floor: 4, limited: 4, entries: 0})
	if got := conflictOf(h.conflicts(3, reads, nil)); got != "history limit" {
		t.Errorf("a snapshot before the entry over the limit by itself gets %s, want history limit", got)
	}
}

// TestTheHistoryCountsTheIDsOfTheDroppedObjects adds an entry that dropped
// two objects. The history counts the bytes of each ID with the bytes of the
// keys, and a drop of the entry takes them away.
func TestTheHistoryCountsTheIDsOfTheDroppedObjects(t *testing.T) {
	h := history{max: 1 << 20}
	h.add(1, []string{"\x01a"}, []catalog.ObjectID{7, 9})
	if want := int64(2 + 2*objectIDBytes); h.size != want || h.entries[0].size != want {
		t.Errorf("the history has the size %d and its entry %d, want %d each", h.size, h.entries[0].size, want)
	}
	h.drop(1)
	if h.size != 0 {
		t.Errorf("the history has the size %d after the drop of its only entry, want 0", h.size)
	}
}

// TestAWriterBeforeAnEntryThatTheLimitDroppedConflicts holds a writer A and a
// reader R while batches commit keys of the size of the limit of the
// history, and then one more key. A commits after the keys of the limit. After
// the key more, the limit drops the oldest entry: A conflicts, runs again,
// and both metrics of the conflicts count it. R only reads, so it commits.
func TestAWriterBeforeAnEntryThatTheLimitDroppedConflicts(t *testing.T) {
	m := newRecordedMetrics()
	l := startWith(t, m)
	batch(t, l, step("CREATE TABLE x (id INT64, PRIMARY KEY (id))"), step("CREATE TABLE y (id INT64, PRIMARY KEY (id))"))
	key := int64(len(rowKey(t, tableOf(t, l, "y"), 1)))
	l.history.max = 3 * key
	writes := []Step{step("INSERT INTO x VALUES (1)")}
	for over, ids := range [][]int64{{1, 2, 3}, {4, 5, 6, 7}} {
		a := begin(t, l)
		runIn(t, a, writes...)
		r := begin(t, l)
		runIn(t, r, step("SELECT * FROM x"))
		for _, id := range ids {
			batch(t, l, step("INSERT INTO y VALUES (?)", i64(id)))
		}
		if m.history != 3*key {
			t.Errorf("the metric of the history has %d bytes, want %d", m.history, 3*key)
		}
		if err := l.commit(t.Context(), r); err != nil {
			t.Errorf("the commit of the reader R = %v, want nil", err)
		}
		err := l.commit(t.Context(), a)
		if over == 0 {
			if err != nil {
				t.Fatalf("the commit of A after keys of the size of the limit = %v, want nil", err)
			}
			batch(t, l, step("DELETE FROM x"))
			continue
		}
		if !errors.Is(err, errHistoryLimit) {
			t.Fatalf("the commit of A after keys over the limit = %v, want errHistoryLimit", err)
		}
		if _, err := l.runConcurrent(t.Context(), &batchRun{parsed: parseSteps(t, writes), steps: writes, limited: true, runs: 1}); err != nil {
			t.Fatalf("the run of A again: %v", err)
		}
	}
	if m.conflicts[kindBatch] != 1 || m.limited[kindBatch] != 1 {
		t.Errorf("the metrics count %d conflicts and %d conflicts of the limit, want 1 and 1", m.conflicts[kindBatch], m.limited[kindBatch])
	}
	checkIDs(t, "x after A", query(t, l, "SELECT * FROM x"), 1)
}
