package queryprocessor

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/loglayer/logtest"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/sql/syntax"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/types"
)

// The tests in this file put the steps of two transactions in a chosen
// order: transaction A takes its snapshot and runs its statements, then
// transaction B runs and commits, and then A commits.

// begin returns a transaction on the last committed state, as a batch that
// runs at the same time as the others takes it. The test closes it at its
// end, when nothing closed it before.
func begin(t *testing.T, l *Leader) *Tx {
	t.Helper()
	view, snap, err := l.snapshot(t.Context(), l.log.CommittedLSN())
	if err != nil {
		t.Fatal(err)
	}
	tx := l.newTx(view, snap)
	t.Cleanup(func() {
		if err := tx.close(); err != nil {
			t.Error(err)
		}
	})
	return tx
}

// parseSteps parses the statements of steps for ExecuteTx.
func parseSteps(t *testing.T, steps []Step) []*syntax.Parsed {
	t.Helper()
	parsed := make([]*syntax.Parsed, len(steps))
	for i, s := range steps {
		p, err := parse(s.SQL, len(s.Params), exec.EntryTransaction)
		if err != nil {
			t.Fatalf("parse %q: %v", s.SQL, err)
		}
		parsed[i] = p
	}
	return parsed
}

// runIn runs the steps in tx, and fails the test on an error.
func runIn(t *testing.T, tx *Tx, steps ...Step) []exec.Result {
	t.Helper()
	res, err := run(t.Context(), tx, batchRun{parsed: parseSteps(t, steps), steps: steps})
	if err != nil {
		t.Fatalf("run %v: %v", steps, err)
	}
	return res
}

// tableOf returns the definition of the table name of the namespace public
// in the last committed state.
func tableOf(t *testing.T, l *Leader, name string) *catalog.Table {
	t.Helper()
	tx := begin(t, l)
	value, found, err := tx.Lookup(catalog.NameKey(catalog.PublicID, name))
	if err != nil || !found {
		t.Fatalf("the name %s: found %t, %v", name, found, err)
	}
	target, err := catalog.DecodeNameTarget(value)
	if err != nil {
		t.Fatal(err)
	}
	value, found, err = tx.Lookup(catalog.DescriptorKey(target.ID))
	if err != nil || !found {
		t.Fatalf("the descriptor of %s: found %t, %v", name, found, err)
	}
	d, err := catalog.DecodeDescriptor(target.ID, value)
	if err != nil {
		t.Fatal(err)
	}
	return d.(*catalog.Table)
}

// rowKey returns the key of the row of the table tab with the primary key
// id.
func rowKey(t *testing.T, tab *catalog.Table, id int64) []byte {
	t.Helper()
	key, err := tab.RowKey(row(i64(id)))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// TestTheRecordKeepsEachReadWithItsStatementAndObject checks the reads that
// a transaction records: the keys and the ranges that each statement reads
// through Get and Scan, each with the index of the statement, the kind of
// its keys, and the ID of its object. A definition that a statement only
// uses is not in the record.
func TestTheRecordKeepsEachReadWithItsStatementAndObject(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	create := begin(t, l)
	runIn(t, create, step("CREATE TABLE t (id INT64, PRIMARY KEY (id))"))
	nameKey := catalog.NameKey(catalog.PublicID, "t")
	want := []Read{
		{Step: 0, Kind: keys.Name, Object: uint64(catalog.PublicID), Lower: nameKey, Upper: append(bytes.Clone(nameKey), 0), point: true},
	}
	if got := create.Reads(); !reflect.DeepEqual(got, want) {
		t.Errorf("the reads of CREATE TABLE are %+v, want %+v", got, want)
	}
	if n := len(create.Writes()); n != 2 {
		t.Errorf("CREATE TABLE wrote %d keys, want 2: the descriptor and the name", n)
	}
	if err := l.commit(t.Context(), create); err != nil {
		t.Fatal(err)
	}

	tab := tableOf(t, l, "t")
	tx := begin(t, l)
	runIn(t, tx, step("SELECT * FROM t"), step("INSERT INTO t VALUES (7)"))
	span := catalog.RowSpan(tab.ID)
	key := rowKey(t, tab, 7)
	got := tx.Reads()
	if len(got) != 2 {
		t.Fatalf("the reads of SELECT and INSERT are %+v, want two", got)
	}
	for i, c := range []struct {
		step         int
		lower, upper []byte
	}{
		{0, span.Start, span.End},
		{1, key, append(bytes.Clone(key), 0)},
	} {
		r := got[i]
		if r.Step != c.step || r.Kind != keys.TableRow || r.Object != uint64(tab.ID) || !bytes.Equal(r.Lower, c.lower) || !bytes.Equal(r.Upper, c.upper) {
			t.Errorf("the read %d is %+v, want the statement %d, the rows of the table %d, and the range %x to %x", i, r, c.step, tab.ID, c.lower, c.upper)
		}
	}
	if s, want := tx.reads.size, len(span.Start)+len(span.End)+len(key); s != want {
		t.Errorf("the record of the reads has the size %d, want %d: the two keys of the range, and the key that INSERT read", s, want)
	}
}

// TestAConflictNeedsAWriteIntoARangeThatTheTransactionRead runs each
// transaction A of the cases, commits a transaction B, and then commits A.
// A conflicts when B wrote into a range that A read: the range that SELECT,
// UPDATE, or DELETE scanned, narrowed by a condition on the primary key, the
// key that INSERT read as absent, and the name that CREATE TABLE read as
// unused. A that only reads never conflicts.
func TestAConflictNeedsAWriteIntoARangeThatTheTransactionRead(t *testing.T) {
	for _, c := range []struct {
		name     string
		a, b     []Step
		conflict bool
	}{
		{"a scan, and an insert into its table", []Step{step("SELECT * FROM t"), step("INSERT INTO u VALUES (1)")}, []Step{step("INSERT INTO t VALUES (2, 'b')")}, true},
		{"a scan, and an insert into another table", []Step{step("SELECT * FROM t"), step("INSERT INTO u VALUES (1)")}, []Step{step("INSERT INTO u VALUES (2)")}, false},
		{"an insert, and an insert of its key", []Step{step("INSERT INTO t VALUES (5, 'a')")}, []Step{step("INSERT INTO t VALUES (5, 'b')")}, true},
		{"an insert, and an insert of another key", []Step{step("INSERT INTO t VALUES (5, 'a')")}, []Step{step("INSERT INTO t VALUES (6, 'b')")}, false},
		{"a create, and a create of its name", []Step{step("CREATE TABLE x (id INT64, PRIMARY KEY (id))")}, []Step{step("CREATE TABLE x (k STRING, PRIMARY KEY (k))")}, true},
		{"a create, and an insert", []Step{step("CREATE TABLE x (id INT64, PRIMARY KEY (id))")}, []Step{step("INSERT INTO t VALUES (2, 'b')")}, false},
		{"a scan by the primary key, and an insert of another key", []Step{step("SELECT * FROM t WHERE id = 1"), step("INSERT INTO u VALUES (1)")}, []Step{step("INSERT INTO t VALUES (2, 'b')")}, false},
		{"an update by the primary key, and an update of its row", []Step{step("UPDATE t SET name = 'x' WHERE id = 1")}, []Step{step("UPDATE t SET name = 'y' WHERE id = 1")}, true},
		{"an update by the primary key, and an insert of another key", []Step{step("UPDATE t SET name = 'x' WHERE id = 1")}, []Step{step("INSERT INTO t VALUES (2, 'b')")}, false},
		{"a delete of a range, and an insert into the range", []Step{step("DELETE FROM t WHERE id >= 1")}, []Step{step("INSERT INTO t VALUES (2, 'b')")}, true},
		{"a delete by the primary key, and an insert of another key", []Step{step("DELETE FROM t WHERE id = 1")}, []Step{step("INSERT INTO t VALUES (2, 'b')")}, false},
		{"only reads, and an insert into its table", []Step{step("SELECT * FROM t")}, []Step{step("INSERT INTO t VALUES (2, 'b')")}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newEnv(t, true).start(t, &fixedClock{t0})
			batch(t, l, step("CREATE TABLE t (id INT64, name STRING, PRIMARY KEY (id))"), step("CREATE TABLE u (id INT64, PRIMARY KEY (id))"), step("INSERT INTO t VALUES (1, 'a')"))
			a := begin(t, l)
			runIn(t, a, c.a...)
			batch(t, l, c.b...)
			err := l.commit(t.Context(), a)
			switch {
			case c.conflict && !errors.Is(err, errConflict):
				t.Errorf("the commit of A = %v, want a conflict", err)
			case !c.conflict && err != nil:
				t.Errorf("the commit of A = %v, want nil", err)
			}
			if n := l.Snapshots().Len(); n != 0 {
				t.Errorf("%d snapshots live after the commit of A, want 0", n)
			}
		})
	}
}

// TestAConflictingBatchRunsAgainAlone commits a transaction between the
// snapshot and the commit of a batch that conflicts. The batch then runs
// again alone, on the state with the commit, and commits.
func TestAConflictingBatchRunsAgainAlone(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	batch(t, l, step(createT), step("CREATE TABLE u (id INT64, PRIMARY KEY (id))"), step("INSERT INTO t VALUES (1, 'a', NULL)"))
	steps := []Step{step("SELECT * FROM t"), step("INSERT INTO u VALUES (1)")}
	a := begin(t, l)
	if res := runIn(t, a, steps...); len(res[0].Rows) != 1 {
		t.Fatalf("the first run of A read %d rows, want 1", len(res[0].Rows))
	}
	batch(t, l, step("INSERT INTO t VALUES (2, 'b', NULL)"))
	if err := l.commit(t.Context(), a); !errors.Is(err, errConflict) {
		t.Fatalf("the commit of A = %v, want a conflict", err)
	}
	res, err := l.runAlone(t.Context(), batchRun{parsed: parseSteps(t, steps), steps: steps})
	if err != nil {
		t.Fatalf("the run of A alone: %v", err)
	}
	checkRows(t, "the SELECT of the run alone", res[0], [][]types.Value{
		{i64(1), str("a"), types.Null()},
		{i64(2), str("b"), types.Null()},
	})
	if got := query(t, l, "SELECT * FROM u"); len(got.Rows) != 1 {
		t.Errorf("u has %d rows after the run alone, want 1", len(got.Rows))
	}
}

// TestTwoTransactionsThatCreateTablesDoNotGiveOneIDTwice creates two tables
// of different names at the same time. Neither reads the counter of the
// object IDs, so both commit without a conflict, with different IDs. The
// counter holds the highest ID after both commits, also when the table with
// the lower ID commits last, and the next table gets an ID above it.
func TestTwoTransactionsThatCreateTablesDoNotGiveOneIDTwice(t *testing.T) {
	e := newEnv(t, true)
	l := e.start(t, &fixedClock{t0})
	a := begin(t, l)
	runIn(t, a, step("CREATE TABLE y (id INT64, PRIMARY KEY (id))"))
	batch(t, l, step("CREATE TABLE x (id INT64, PRIMARY KEY (id))"))
	if err := l.commit(t.Context(), a); err != nil {
		t.Fatalf("the commit of A = %v, want no conflict", err)
	}
	x, y := tableOf(t, l, "x").ID, tableOf(t, l, "y").ID
	if x == y {
		t.Fatalf("the tables x and y have one ID %d", x)
	}
	if got := highestID(t, lastState(t, e)); got != max(x, y) {
		t.Errorf("the counter of the object IDs holds %d after both commits, want %d", got, max(x, y))
	}
	batch(t, l, step("CREATE TABLE z (id INT64, PRIMARY KEY (id))"))
	if z := tableOf(t, l, "z").ID; z <= max(x, y) {
		t.Errorf("the next table has the ID %d, want more than %d", z, max(x, y))
	}
}

// keyIs is a precondition that holds when the state has the value want at
// key, or has no value at key when want is nil.
type keyIs struct {
	key, want []byte
}

func (p keyIs) Check(state kv.Reader) error {
	value, found, err := state.Get(p.key)
	if err != nil {
		return err
	}
	if found != (p.want != nil) || !bytes.Equal(value, p.want) {
		return errPreconditionFailed
	}
	return nil
}

var errPreconditionFailed = errors.New("the precondition does not hold")

// TestAPreconditionIsCheckedOnTheSnapshotAndItsReadsJoinTheConflicts checks
// a precondition of transaction A on its snapshot. A transaction B that
// writes the key of the check after the snapshot makes A conflict, whether
// the check held or not. Without such a write, A fails with the error of a
// check that does not hold.
func TestAPreconditionIsCheckedOnTheSnapshotAndItsReadsJoinTheConflicts(t *testing.T) {
	key := catalog.NameKey(catalog.PublicID, "k")
	for _, c := range []struct {
		name   string
		want   []byte
		bWrite bool
		err    error
	}{
		{"holds, and no write", nil, false, nil},
		{"does not hold, and no write", []byte("v"), false, errPreconditionFailed},
		{"holds, and a write of its key", nil, true, errConflict},
		{"does not hold, and a write of its key", []byte("v"), true, errConflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newEnv(t, true).start(t, &fixedClock{t0})
			a := begin(t, l)
			a.Require(keyIs{key: key, want: c.want})
			a.Put(catalog.NameKey(catalog.PublicID, "other"), []byte("a"))
			b := begin(t, l)
			if c.bWrite {
				b.Put(key, []byte("b"))
			} else {
				b.Put(catalog.NameKey(catalog.PublicID, "elsewhere"), []byte("b"))
			}
			if err := l.commit(t.Context(), b); err != nil {
				t.Fatal(err)
			}
			if err := l.commit(t.Context(), a); !errors.Is(err, c.err) || (c.err == nil) != (err == nil) {
				t.Errorf("the commit of A = %v, want %v", err, c.err)
			}
		})
	}
}

// orderedLog is a Log Layer in memory that passes the entries to the State
// Machine in the goroutine of the leader. So it fixes the order of two steps
// of a commit: the State Machine applies the entry, and the leader reads
// the LSN that the State Machine applied, after it added the entry to the
// history. With applyFirst, Append passes the entry before it returns, and
// the leader reads the entry applied. Otherwise WaitCommitted passes it,
// after that read.
type orderedLog struct {
	*recordingLog
	machine    *statemachine.Machine
	applyFirst bool
}

func (l *orderedLog) Append(ctx context.Context, data []byte) (logentry.LSN, error) {
	lsn, err := l.recordingLog.Append(ctx, data)
	if err != nil || !l.applyFirst {
		return lsn, err
	}
	return lsn, logtest.RunTo(ctx, l.recordingLog, l.machine, lsn)
}

func (l *orderedLog) WaitCommitted(ctx context.Context, lsn logentry.LSN) error {
	if err := logtest.RunTo(ctx, l.recordingLog, l.machine, lsn); err != nil {
		return err
	}
	return l.recordingLog.WaitCommitted(ctx, lsn)
}

// TestTheHistoryDropsTheEntriesThatNoSnapshotIsBefore commits batches while
// a transaction holds an old snapshot. The history keeps the entries after
// that snapshot, and drops them after the transaction ends.
//
// With no live snapshot, a commit drops the entries up to the LSN that the
// State Machine applied when the commit read it. The State Machine can
// apply the entry of the commit before that read. The commit then drops its
// own entry too, and a transaction whose snapshot is before that entry
// conflicts. The test runs in both orders.
func TestTheHistoryDropsTheEntriesThatNoSnapshotIsBefore(t *testing.T) {
	for _, c := range []struct {
		name       string
		applyFirst bool
		// kept is the count of the last entries that the history keeps
		// after a commit with no live snapshot.
		kept int
	}{
		{"the entry applied after the read of the applied LSN", false, 1},
		{"the entry applied before the read of the applied LSN", true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, false)
			l, err := Start(t.Context(), Config{
				Log:   &orderedLog{recordingLog: e.log, machine: e.machine, applyFirst: c.applyFirst},
				Views: e.machine.Views(),
				Clock: &fixedClock{t0},
			})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			checkLast := func(when string) {
				t.Helper()
				n, floor, want := len(l.history.entries), l.history.floor, l.appended-logentry.LSN(c.kept)
				if n != c.kept || floor != want {
					t.Errorf("the history %s has %d entries after LSN %d, want %d after LSN %d", when, n, floor, c.kept, want)
				}
			}
			batch(t, l, step("CREATE TABLE t (id INT64, PRIMARY KEY (id))"))
			checkLast("while no snapshot lives")
			old := begin(t, l)
			runIn(t, old, step("SELECT * FROM t"))
			for i := range 3 {
				batch(t, l, step("INSERT INTO t VALUES (?)", i64(int64(i))))
			}
			if n := len(l.history.entries); n != 3 {
				t.Errorf("the history has %d entries after the old snapshot, want 3", n)
			}
			if err := l.commit(t.Context(), old); err != nil {
				t.Fatal(err)
			}
			batch(t, l, step("INSERT INTO t VALUES (9)"))
			checkLast("after the old snapshot ended")
		})
	}
}

// TestTheHistoryCountsADroppedEntryAsAConflict checks a transaction whose
// snapshot is before the entries that the history dropped. The history no
// longer knows what they wrote, so the transaction conflicts.
func TestTheHistoryCountsADroppedEntryAsAConflict(t *testing.T) {
	var h history
	reads := newReadIndex([]Read{pointRead(0, []byte("\x01a"))})
	h.add(5, []string{"\x01b"}, nil)
	h.add(6, []string{"\x01c"}, nil)
	if h.conflicts(4, reads, nil) != nil {
		t.Error("a read of a key that no entry wrote conflicts")
	}
	h.drop(5)
	if got := conflictOf(h.conflicts(4, reads, nil)); got != "conflict" {
		t.Errorf("a snapshot before the dropped entries gets %s, want conflict", got)
	}
	if h.conflicts(5, reads, nil) != nil {
		t.Error("a snapshot at the dropped entries conflicts")
	}
	if len(h.entries) != 1 || h.entries[0].lsn != 6 {
		t.Errorf("the history after the drop at LSN 5 has %+v, want the entry at LSN 6", h.entries)
	}
	h.add(7, []string{"\x01a"}, nil)
	if conflictOf(h.conflicts(6, reads, nil)) != "conflict" || h.conflicts(7, reads, nil) != nil {
		t.Error("the entry at LSN 7 wrote the key of the read: a snapshot at LSN 6 must conflict, and one at LSN 7 must not")
	}
}

// TestAReadHoldsTheKeysOfItsRange checks which keys a set of reads holds:
// the key of a point read, the keys of a range up to its end, and every key
// after the start of a range with no end. Both ways of the search give the
// same answers.
func TestAReadHoldsTheKeysOfItsRange(t *testing.T) {
	reads := newReadIndex([]Read{
		spanRead(0, []byte("\x01c"), []byte("\x01f")),
		pointRead(1, []byte("\x01a")),
		spanRead(2, []byte("\x01d"), []byte("\x01e")),
		spanRead(3, []byte("\x01x"), nil),
	})
	for key, want := range map[string]bool{
		"\x01":      false,
		"\x01a":     true,
		"\x01a\x00": false,
		"\x01b":     false,
		"\x01c":     true,
		"\x01e":     true,
		"\x01ez":    true,
		"\x01f":     false,
		"\x01w":     false,
		"\x01x":     true,
		"\x02":      true,
	} {
		if got := reads.holds(key); got != want {
			t.Errorf("holds(%q) = %t, want %t", key, got, want)
		}
		// More keys than reads search the keys for each read.
		many := []string{key, key + "\xff1", key + "\xff2", key + "\xff3", key + "\xff4"}
		if got := reads.overlaps(many[:1]); got != want {
			t.Errorf("overlaps(%q) = %t, want %t", key, got, want)
		}
		if got, wantMany := reads.overlaps(many), want || inAnyRead(reads, many[1:]); got != wantMany {
			t.Errorf("overlaps(%q) = %t, want %t", many, got, wantMany)
		}
	}
}

// inAnyRead reports whether a key of keys is in a read of x, by a check of
// each read.
func inAnyRead(x *readIndex, keys []string) bool {
	for _, k := range keys {
		for _, r := range x.reads {
			if k >= string(r.Lower) && (r.Upper == nil || k < string(r.Upper)) {
				return true
			}
		}
	}
	return false
}

// TestTheSizesOfTheWritesAndTheReadsHaveLimits fills the writes and the
// record of the reads of transactions up to their limits. A transaction at
// a limit goes on. One byte more fails with TX_TOO_LARGE, also at each later
// read. A write counts its key and its value, a write again at a key counts
// only its last value, and a delete counts its key.
func TestTheSizesOfTheWritesAndTheReadsHaveLimits(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	probe := catalog.NameKey(catalog.PublicID, "probe")

	b := newBuffer()
	b.put([]byte("key"), []byte("value"))
	b.put([]byte("key"), []byte("v"))
	b.del([]byte("gone"))
	if b.size != len("key")+len("v")+len("gone") {
		t.Errorf("the size of the writes is %d, want %d", b.size, len("key")+len("v")+len("gone"))
	}

	key := catalog.NameKey(catalog.PublicID, "big")
	for _, over := range []int{0, 1} {
		tx := begin(t, l)
		tx.Put(key, make([]byte, maxWriteBytes-len(key)+over))
		_, _, err := tx.Get(probe)
		if over == 0 && (err != nil || tx.failed() != nil) {
			t.Errorf("a read after writes of %d bytes = %v, want nil", maxWriteBytes, err)
		}
		if over == 1 {
			wantReason(t, "a read after writes of one byte over the limit", err, reasons.TxTooLarge)
			_, _, err = tx.Lookup(probe)
			wantReason(t, "a second read after writes of one byte over the limit", err, reasons.TxTooLarge)
		}
		tx.Delete(key)
		if over == 1 {
			wantReason(t, "the failure after a delete brings the writes under the limit", tx.failed(), reasons.TxTooLarge)
		}
	}

	for _, over := range []int{0, 1} {
		tx := begin(t, l)
		// One range, and then reads of one key up to the limit. A second
		// read of a key counts again.
		lower, upper := catalog.NamePrefix(catalog.PublicID), catalog.NamePrefix(catalog.PublicID+1)
		err := tx.Scan(lower, upper, func(_, _ []byte) error { return nil })
		size := len(lower) + len(upper)
		empty := len(catalog.NameKey(catalog.PublicID, ""))
		for err == nil && size < maxReadBytes+over {
			k := catalog.NameKey(catalog.PublicID, strings.Repeat("a", min(1000, maxReadBytes+over-size-empty)))
			_, _, err = tx.Get(k)
			size += len(k)
		}
		if size != maxReadBytes+over {
			t.Fatalf("the reads add up to %d bytes, want %d", size, maxReadBytes+over)
		}
		if over == 0 && err != nil {
			t.Errorf("reads of %d bytes = %v, want nil", maxReadBytes, err)
		}
		if over == 1 {
			wantReason(t, "reads of one byte over the limit", err, reasons.TxTooLarge)
			err = tx.Scan(lower, upper, func(_, _ []byte) error { return nil })
			wantReason(t, "a scan after reads of one byte over the limit", err, reasons.TxTooLarge)
		}
	}
}

// TestTheCommitOfAFailedTransactionAppendsNothing commits a transaction
// whose writes went over their limit. The commit fails with TX_TOO_LARGE,
// and appends no entry.
func TestTheCommitOfAFailedTransactionAppendsNothing(t *testing.T) {
	e := newEnv(t, true)
	l := e.start(t, &fixedClock{t0})
	before := e.log.CommittedLSN()
	tx := begin(t, l)
	tx.Put(catalog.NameKey(catalog.PublicID, "big"), make([]byte, maxWriteBytes))
	wantReason(t, "the commit of writes over the limit", l.commit(t.Context(), tx), reasons.TxTooLarge)
	if after := e.log.CommittedLSN(); after != before {
		t.Errorf("the failed commit appended the entries up to LSN %d after LSN %d, want none", after, before)
	}
	if n := l.Snapshots().Len(); n != 0 {
		t.Errorf("%d snapshots live after the failed commit, want 0", n)
	}
}
