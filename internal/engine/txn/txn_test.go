package txn

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/loglayer/logtest"
	"github.com/osmiadb/osmia/internal/loglayer/mem"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/types"
	"github.com/osmiadb/osmia/internal/vfs"
)

// t0 is the time of the clock of the tests.
var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// fixedClock is a clock whose time the test sets.
type fixedClock struct{ now time.Time }

func (c *fixedClock) Now() time.Time { return c.now }

// recordingLog is a Log Layer in memory that keeps the bytes of each entry
// that Append took, in the order of their LSNs.
type recordingLog struct {
	*mem.Log
	entries [][]byte
}

func (l *recordingLog) Append(ctx context.Context, data []byte) (statemachine.LSN, error) {
	lsn, err := l.Log.Append(ctx, data)
	if err == nil {
		l.entries = append(l.entries, bytes.Clone(data))
	}
	return lsn, err
}

// env is a Log Layer in memory and a State Machine in memory that the Log
// Layer feeds.
type env struct {
	log     *recordingLog
	machine *statemachine.Machine
	run     *logtest.Run
}

// newEnv returns an env with the empty state. With feed, a run of the Log
// Layer passes each committed entry to the State Machine. The test ends the
// run and closes both at its end.
func newEnv(t *testing.T, feed bool) *env {
	t.Helper()
	m, err := statemachine.Open(vfs.NewMem(), "state", statemachine.Options{})
	if err != nil {
		t.Fatalf("open the state machine: %v", err)
	}
	e := &env{log: &recordingLog{Log: mem.New()}, machine: m}
	if feed {
		e.run = logtest.Start(t.Context(), e.log, m)
	}
	t.Cleanup(func() {
		if e.run != nil {
			if err := e.run.Stop(); !errors.Is(err, context.Canceled) {
				t.Errorf("the run of the log layer ended with %v, want the end of its context", err)
			}
		}
		if err := m.Close(); err != nil {
			t.Errorf("close the state machine: %v", err)
		}
		if err := e.log.Close(); err != nil {
			t.Errorf("close the log layer: %v", err)
		}
	})
	return e
}

// start starts a leader on e with the clock c and the validator v.
func (e *env) start(t *testing.T, c clock.Clock, v Validator) *Leader {
	t.Helper()
	l, err := Start(t.Context(), Config{Log: e.log, Views: e.machine.Views(), Clock: c, Validator: v})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return l
}

// step returns the step of the statement sql with the values params.
func step(sql string, params ...types.Value) Step { return Step{SQL: sql, Params: params} }

// batch runs the steps as one batch, and fails the test on an error.
func batch(t *testing.T, l *Leader, steps ...Step) []exec.Result {
	t.Helper()
	res, err := l.ExecuteTx(t.Context(), steps, nil)
	if err != nil {
		t.Fatalf("ExecuteTx: %v", err)
	}
	return res
}

// query runs the query sql, and fails the test on an error.
func query(t *testing.T, l *Leader, sql string) exec.Result {
	t.Helper()
	res, err := l.Query(t.Context(), sql, nil)
	if err != nil {
		t.Fatalf("Query %q: %v", sql, err)
	}
	return res
}

// wantReason fails the test when err is not the error want of the list.
func wantReason(t *testing.T, what string, err error, want reasons.Error) {
	t.Helper()
	e, ok := errors.AsType[*dberr.Error](err)
	if !ok || e.Reason() != want {
		t.Errorf("%s = %v, want the error %s (%s)", what, err, want.Reason(), want.Code())
	}
}

// row returns the values as one row.
func row(values ...types.Value) []types.Value { return values }

var (
	i64 = types.Int64Value
	str = types.StringValue
)

// The table of the tests, and its rows.
const createT = "CREATE TABLE t (id INT64, name STRING, ok Nullable(BOOL), PRIMARY KEY (id))"

var tColumns = []exec.Column{
	{Name: "id", Type: types.Type{Kind: types.Int64}},
	{Name: "name", Type: types.Type{Kind: types.String}},
	{Name: "ok", Type: types.Type{Kind: types.Bool, Nullable: true}},
}

// TestABatchReadsItsOwnWritesAndLaterReadersReadTheCommit creates a table,
// inserts rows, and reads them in one batch. A later batch and a query read
// the committed rows.
func TestABatchReadsItsOwnWritesAndLaterReadersReadTheCommit(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0}, nil)
	res := batch(t, l,
		step(createT),
		step("INSERT INTO t VALUES (?, ?, ?), (1, 'a', NULL)", i64(2), str("b"), types.BoolValue(true)),
		step("SELECT * FROM t"))
	want := [][]types.Value{row(i64(1), str("a"), types.Null()), row(i64(2), str("b"), types.BoolValue(true))}
	if r := res[0]; r.HasCount || r.Columns != nil {
		t.Errorf("the result of CREATE TABLE = %+v, want no count and no rows", r)
	}
	if r := res[1]; !r.HasCount || r.Count != 2 || r.Columns != nil {
		t.Errorf("the result of INSERT = %+v, want the count 2 and no rows", r)
	}
	checkRows(t, "SELECT in the batch", res[2], want)
	checkRows(t, "SELECT in a later batch", batch(t, l, step("SELECT * FROM t"))[0], want)
	checkRows(t, "Query", query(t, l, "SELECT * FROM t"), want)
	if n := l.Snapshots().Len(); n != 0 {
		t.Errorf("%d snapshots live after the batches and the query ended, want 0", n)
	}
}

// checkRows fails the test when the result of a SELECT of the table t does
// not have the rows want, in that order.
func checkRows(t *testing.T, what string, res exec.Result, want [][]types.Value) {
	t.Helper()
	if !res.HasCount || res.Count != uint64(len(want)) || !reflect.DeepEqual(res.Columns, tColumns) || !reflect.DeepEqual(res.Rows, want) {
		t.Errorf("%s = %+v, want the count %d, the columns %+v, and the rows %+v", what, res, len(want), tColumns, want)
	}
}

// TestAScanReadsTheWritesOfTheTransactionInTheOrderOfTheKeys writes keys
// before, between, over, and after the keys of the state, and deletes one.
// The keys of the test are after the keys of the catalog.
// A scan reads them in the order of the keys, Get reads the last write, and
// only Get and Scan record a read.
func TestAScanReadsTheWritesOfTheTransactionInTheOrderOfTheKeys(t *testing.T) {
	e := newEnv(t, true)
	data, err := statemachine.EncodeEntry(statemachine.Entry{LeaderTime: t0, Effects: []statemachine.Effect{
		statemachine.TablePut{Key: []byte("b"), Value: []byte("b0")},
		statemachine.TablePut{Key: []byte("d"), Value: []byte("d0")},
		statemachine.TablePut{Key: []byte("f"), Value: []byte("f0")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	lsn, err := e.log.Append(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.run.WaitApplied(t.Context(), lsn); err != nil {
		t.Fatal(err)
	}
	l := e.start(t, &fixedClock{t0}, nil)
	view, snap, err := l.snapshot(t.Context(), l.appended)
	if err != nil {
		t.Fatal(err)
	}
	tx := newTx(view, snap, l.snapshots)
	defer func() {
		if err := tx.close(); err != nil {
			t.Error(err)
		}
	}()
	tx.Put([]byte("a"), []byte("a1"))
	tx.Put([]byte("d"), []byte("d1"))
	tx.Put([]byte("c"), []byte("c1"))
	tx.Delete([]byte("f"))
	tx.Put([]byte("g"), []byte("g1"))
	tx.Delete([]byte("x"))
	scan := func(lower, upper string) string {
		var got []string
		var up []byte
		if upper != "" {
			up = []byte(upper)
		}
		if err := tx.Scan([]byte(lower), up, func(key, value []byte) error {
			got = append(got, string(key)+"="+string(value))
			return nil
		}); err != nil {
			t.Fatalf("Scan: %v", err)
		}
		return fmtList(got)
	}
	for _, c := range []struct{ lower, upper, want string }{
		{"a", "", "a=a1 b=b0 c=c1 d=d1 g=g1"},
		{"b", "d", "b=b0 c=c1"},
		{"c", "g", "c=c1 d=d1"},
		{"e", "", "g=g1"},
	} {
		if got := scan(c.lower, c.upper); got != c.want {
			t.Errorf("Scan(%q, %q) = %s, want %s", c.lower, c.upper, got, c.want)
		}
	}
	for key, want := range map[string]string{"a": "a1", "b": "b0", "d": "d1", "f": "", "x": ""} {
		value, found, err := tx.Get([]byte(key))
		if err != nil || found != (want != "") || string(value) != want {
			t.Errorf("Get(%q) = %q, %t, %v, want %q", key, value, found, err, want)
		}
	}
	before := len(tx.Reads())
	if _, _, err := tx.Lookup([]byte("b")); err != nil {
		t.Fatal(err)
	}
	if n := len(tx.Reads()); n != before || n != 9 {
		t.Errorf("the transaction recorded %d reads after Lookup, %d before, want 9: 4 scans and 5 keys", n, before)
	}
}

// fmtList joins the items with spaces.
func fmtList(items []string) string {
	var b bytes.Buffer
	for i, s := range items {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(s)
	}
	return b.String()
}

// TestStartCommitsTheCatalogOnce starts a leader on the empty state, which
// commits the entry of the catalog, and a second leader on that state,
// which commits nothing.
func TestStartCommitsTheCatalogOnce(t *testing.T) {
	e := newEnv(t, true)
	e.start(t, &fixedClock{t0}, nil)
	if n := len(e.log.entries); n != 1 {
		t.Fatalf("the first leader appended %d entries, want 1", n)
	}
	got, err := statemachine.DecodeEntry(1, e.log.entries[0])
	if err != nil {
		t.Fatal(err)
	}
	want, err := catalog.Bootstrap()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Effects, sortedEffects(want)) {
		t.Errorf("the first entry has the effects %v, want the effects of catalog.Bootstrap %v", got.Effects, want)
	}
	e.start(t, &fixedClock{t0}, nil)
	if n := len(e.log.entries); n != 1 {
		t.Errorf("the second leader appended %d entries, want none", n-1)
	}
}

// sortedEffects returns the puts of effects in the order of their keys.
func sortedEffects(effects []statemachine.Effect) []statemachine.Effect {
	b := newBuffer()
	for _, eff := range effects {
		p := eff.(statemachine.TablePut)
		b.put(p.Key, p.Value)
	}
	return b.effects()
}

// TestStartRefusesAStateBehindTheCommittedEntries starts a leader on a State
// Machine that has not applied the committed entry.
func TestStartRefusesAStateBehindTheCommittedEntries(t *testing.T) {
	e := newEnv(t, false)
	data, err := statemachine.EncodeEntry(statemachine.Entry{LeaderTime: t0})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.log.Append(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	if _, err := Start(t.Context(), Config{Log: e.log, Views: e.machine.Views(), Clock: &fixedClock{t0}}); err == nil {
		t.Error("Start succeeded on a state machine that applied no entry, while the log layer committed 1")
	}
}

// TestTheLeaderTimeDoesNotGoBackFromTheLastEntry starts a leader whose clock
// is behind the leader time of the last entry. Its entries have that leader
// time, so the State Machine applies them.
func TestTheLeaderTimeDoesNotGoBackFromTheLastEntry(t *testing.T) {
	e := newEnv(t, true)
	last := t0.Add(time.Hour)
	data, err := statemachine.EncodeEntry(statemachine.Entry{LeaderTime: last})
	if err != nil {
		t.Fatal(err)
	}
	lsn, err := e.log.Append(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.run.WaitApplied(t.Context(), lsn); err != nil {
		t.Fatal(err)
	}
	l := e.start(t, &fixedClock{t0}, nil)
	batch(t, l, step(createT))
	for i, data := range e.log.entries[1:] {
		got, err := statemachine.DecodeEntry(lsn+statemachine.LSN(i)+1, data)
		if err != nil {
			t.Fatal(err)
		}
		if !got.LeaderTime.Equal(last) {
			t.Errorf("the entry at LSN %d has the leader time %v, want %v", got.LSN, got.LeaderTime, last)
		}
	}
	if err := e.run.WaitApplied(t.Context(), e.log.CommittedLSN()); err != nil {
		t.Errorf("the state machine did not apply the entries of the leader: %v", err)
	}
}

// TestARefusedOrFailedStatementCommitsNothing sends batches whose
// statements the leader refuses, or that fail while they run, and queries
// that the leader refuses. None appends an entry.
func TestARefusedOrFailedStatementCommitsNothing(t *testing.T) {
	e := newEnv(t, true)
	l := e.start(t, &fixedClock{t0}, nil)
	batch(t, l, step(createT), step("INSERT INTO t VALUES (1, 'a', NULL)"))
	for _, c := range []struct {
		name  string
		steps []Step
		want  reasons.Error
	}{
		{"a syntax error", []Step{step("SELEC * FROM t")}, reasons.SqlSyntax},
		{"too many values of parameters", []Step{step("SELECT * FROM t", i64(1))}, reasons.InvalidRequest},
		{"a statement of operational control", []Step{step("PAUSE JOB j")}, reasons.InvalidRequest},
		{"BEGIN", []Step{step("BEGIN")}, reasons.InvalidRequest},
		{"UPDATE with RETURNING", []Step{step("UPDATE t SET name = 'b' RETURNING id")}, reasons.Unimplemented},
		{"DELETE with RETURNING", []Step{step("DELETE FROM t RETURNING id")}, reasons.Unimplemented},
		{"a read of a table that the batch dropped", []Step{step("DROP TABLE t"), step("SELECT * FROM t")}, reasons.ObjectNotFound},
		{"ALTER TABLE", []Step{step("ALTER TABLE t ADD COLUMN c INT64")}, reasons.Unimplemented},
		{"SELECT DISTINCT", []Step{step("SELECT DISTINCT * FROM t")}, reasons.Unimplemented},
		{"a missing table", []Step{step("SELECT * FROM missing")}, reasons.ObjectNotFound},
		{"a missing namespace", []Step{step("SELECT * FROM nowhere.t")}, reasons.ObjectNotFound},
		{"a table that exists", []Step{step("CREATE TABLE t (id INT64, PRIMARY KEY (id))")}, reasons.ObjectAlreadyExists},
		{"no primary key", []Step{step("CREATE TABLE u (id INT64)")}, reasons.InvalidRequest},
		{"a Nullable primary key", []Step{step("CREATE TABLE u (id Nullable(INT64), PRIMARY KEY (id))")}, reasons.InvalidRequest},
		{"a reserved name of a constraint", []Step{step("CREATE TABLE u (id INT64, CONSTRAINT _k PRIMARY KEY (id))")}, reasons.InvalidValue},
		{"a type that is not built", []Step{step("CREATE TABLE u (id UUID, PRIMARY KEY (id))")}, reasons.Unimplemented},
		{"two columns with one name", []Step{step("CREATE TABLE u (id INT64, id STRING, PRIMARY KEY (id))")}, reasons.ObjectAlreadyExists},
		{"NULL in a column without NULL", []Step{step("INSERT INTO t VALUES (2, NULL, NULL)")}, reasons.NotNullViolation},
		{"a missing column", []Step{step("INSERT INTO t (id, nope) VALUES (2, 1)")}, reasons.ObjectNotFound},
		{"a column without a value", []Step{step("INSERT INTO t (id) VALUES (2)")}, reasons.NotNullViolation},
		{"a literal of another type", []Step{step("INSERT INTO t VALUES (TRUE, 'a', NULL)")}, reasons.TypeMismatch},
		{"a parameter of another type", []Step{step("INSERT INTO t VALUES (?, 'a', NULL)", str("2"))}, reasons.TypeMismatch},
		{"an integer out of range", []Step{step("INSERT INTO t VALUES (99999999999999999999, 'a', NULL)")}, reasons.ValueOutOfRange},
		{"a row with too few values", []Step{step("INSERT INTO t VALUES (2, 'a')")}, reasons.InvalidRequest},
		{"a primary key that exists", []Step{step("INSERT INTO t VALUES (2, 'a', NULL)"), step("INSERT INTO t VALUES (1, 'b', NULL)")}, reasons.UniqueViolation},
		{"a primary key twice in one statement", []Step{step("INSERT INTO t VALUES (2, 'a', NULL), (2, 'b', NULL)")}, reasons.UniqueViolation},
		{"a failure after DDL", []Step{step("CREATE TABLE u (id INT64, PRIMARY KEY (id))"), step("INSERT INTO u VALUES (NULL)")}, reasons.NotNullViolation},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := e.log.CommittedLSN()
			_, err := l.ExecuteTx(t.Context(), c.steps, nil)
			wantReason(t, "ExecuteTx", err, c.want)
			if after := e.log.CommittedLSN(); after != before {
				t.Errorf("the batch committed the entries from LSN %d up to LSN %d, want none", before+1, after)
			}
		})
	}
	for _, c := range []struct {
		name, sql string
		want      reasons.Error
	}{
		{"INSERT", "INSERT INTO t VALUES (2, 'a', NULL)", reasons.InvalidRequest},
		{"CREATE TABLE", "CREATE TABLE u (id INT64, PRIMARY KEY (id))", reasons.InvalidRequest},
		{"EXPLAIN", "EXPLAIN SELECT * FROM t", reasons.Unimplemented},
	} {
		t.Run("Query of "+c.name, func(t *testing.T) {
			_, err := l.Query(t.Context(), c.sql, nil)
			wantReason(t, "Query", err, c.want)
		})
	}
	checkRows(t, "SELECT after the refused batches", query(t, l, "SELECT * FROM t"), [][]types.Value{row(i64(1), str("a"), types.Null())})
	res := batch(t, l, step("CREATE TABLE IF NOT EXISTS t (other INT64, PRIMARY KEY (other))"))
	if len(res) != 1 || res[0].HasCount {
		t.Errorf("CREATE TABLE IF NOT EXISTS of a table that exists = %+v, want one result with no count", res)
	}
	checkRows(t, "SELECT after CREATE TABLE IF NOT EXISTS", query(t, l, "SELECT * FROM t"), [][]types.Value{row(i64(1), str("a"), types.Null())})
	if n := l.Snapshots().Len(); n != 0 {
		t.Errorf("%d snapshots live after the batches ended, want 0", n)
	}
}

// recordingValidator is a validator that keeps what the leader gave it, and
// refuses each commit with refuse when refuse is not nil.
type recordingValidator struct {
	refuse   error
	reads    [][]Read
	writes   [][]statemachine.Effect
	appended []statemachine.LSN
	// live is the number of the live snapshots, and oldest is the oldest
	// one, at each call of Validate.
	live   []int
	oldest []statemachine.LSN
	// leader is the leader whose snapshots Validate looks at.
	leader *Leader
}

func (v *recordingValidator) Validate(tx *Tx) error {
	v.reads = append(v.reads, tx.Reads())
	v.writes = append(v.writes, tx.Writes())
	snaps := v.leader.Snapshots()
	oldest, _ := snaps.Oldest()
	v.live, v.oldest = append(v.live, snaps.Len()), append(v.oldest, oldest.LSN)
	if oldest.LSN != tx.Snapshot().LSN {
		return errors.New("the oldest snapshot is not the snapshot of the transaction")
	}
	return v.refuse
}

func (v *recordingValidator) Appended(_ *Tx, lsn statemachine.LSN) {
	v.appended = append(v.appended, lsn)
}

// TestTheCommitGivesTheValidatorTheReadsAndTheWrites checks what a commit
// gives to the validator: the keys and the ranges that each statement read
// through Get and Scan, and not the definitions that a statement only used,
// and the writes. A validator that refuses aborts the commit.
func TestTheCommitGivesTheValidatorTheReadsAndTheWrites(t *testing.T) {
	e := newEnv(t, true)
	v := &recordingValidator{}
	l := e.start(t, &fixedClock{t0}, v)
	v.leader = l
	batch(t, l, step("CREATE TABLE t (id INT64, PRIMARY KEY (id))"))
	lsn := e.log.CommittedLSN()
	batch(t, l, step("SELECT * FROM t"), step("INSERT INTO t VALUES (7)"))
	if !reflect.DeepEqual(v.appended, []statemachine.LSN{lsn, lsn + 1}) {
		t.Errorf("the validator got the LSNs %v, want %v", v.appended, []statemachine.LSN{lsn, lsn + 1})
	}
	tableKey := catalog.NameKey(catalog.PublicID, "t")
	if want := []Read{{Step: 0, Lower: tableKey, Upper: append(bytes.Clone(tableKey), 0)}}; !reflect.DeepEqual(v.reads[0], want) {
		t.Errorf("the reads of CREATE TABLE are %x, want %x", v.reads[0], want)
	}
	if n := len(v.writes[0]); n != 3 {
		t.Errorf("CREATE TABLE wrote %d keys, want 3: the descriptor, the name, and the id_counter", n)
	}
	value, err := l.Query(t.Context(), "SELECT * FROM t", nil)
	if err != nil || len(value.Rows) != 1 {
		t.Fatalf("Query = %+v, %v, want one row", value, err)
	}
	desc := catalog.NewTable(2)
	if _, err := desc.AddColumn("id", types.Type{Kind: types.Int64}); err != nil {
		t.Fatal(err)
	}
	if err := desc.SetPrimaryKey("_pkey", []catalog.ColumnID{1}); err != nil {
		t.Fatal(err)
	}
	key, _, err := desc.EncodeRow(row(i64(7)))
	if err != nil {
		t.Fatal(err)
	}
	span := catalog.RowSpan(2)
	want := []Read{{Step: 0, Lower: span.Start, Upper: span.End}, {Step: 1, Lower: key, Upper: append(bytes.Clone(key), 0)}}
	if !reflect.DeepEqual(v.reads[1], want) {
		t.Errorf("the reads of SELECT and INSERT are %x, want %x", v.reads[1], want)
	}
	if !reflect.DeepEqual(v.live, []int{1, 1}) || v.oldest[1] != lsn {
		t.Errorf("Validate found %v live snapshots, the oldest at the LSNs %v, want 1 at each, the second at LSN %d", v.live, v.oldest, lsn)
	}

	v.refuse = dberr.New(reasons.TxConflict, "refused by the test")
	before := e.log.CommittedLSN()
	_, err = l.ExecuteTx(t.Context(), []Step{step("INSERT INTO t VALUES (8)")}, nil)
	wantReason(t, "ExecuteTx with a validator that refuses", err, reasons.TxConflict)
	if after := e.log.CommittedLSN(); after != before {
		t.Errorf("the refused batch committed the entries up to LSN %d after LSN %d, want none", after, before)
	}
	if n := l.Snapshots().Len(); n != 0 {
		t.Errorf("%d snapshots live after the refused batch, want 0", n)
	}
}

// TestDrainWaitsForTheTransactionsInProgress begins a transaction, drains,
// and ends the transaction. The drain refuses each new transaction, and
// returns when the transaction ends.
func TestDrainWaitsForTheTransactionsInProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &Leader{}
		if err := l.begin(); err != nil {
			t.Fatal(err)
		}
		drained := make(chan error, 1)
		go func() { drained <- l.Drain(t.Context()) }()
		synctest.Wait()
		if len(drained) != 0 {
			t.Fatal("Drain returned while a transaction is in progress")
		}
		wantReason(t, "begin while Drain waits", l.begin(), reasons.LeaderUnavailable)
		l.end()
		if err := <-drained; err != nil {
			t.Errorf("Drain = %v after the transaction ended, want nil", err)
		}
		if err := l.Drain(t.Context()); err != nil {
			t.Errorf("a second Drain = %v, want nil", err)
		}
	})
}

// TestDrainFailsWhenItsContextEnds drains while a transaction is in
// progress, with a context that has ended.
func TestDrainFailsWhenItsContextEnds(t *testing.T) {
	l := &Leader{}
	if err := l.begin(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := l.Drain(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Drain = %v, want the end of its context", err)
	}
	l.end()
}

// TestADrainedLeaderRefusesBatchesAndQueries drains a leader, and sends a
// batch and a query.
func TestADrainedLeaderRefusesBatchesAndQueries(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0}, nil)
	batch(t, l, step(createT))
	if err := l.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err := l.ExecuteTx(t.Context(), []Step{step("SELECT * FROM t")}, nil)
	wantReason(t, "ExecuteTx after Drain", err, reasons.LeaderUnavailable)
	_, err = l.Query(t.Context(), "SELECT * FROM t", nil)
	wantReason(t, "Query after Drain", err, reasons.LeaderUnavailable)
}
