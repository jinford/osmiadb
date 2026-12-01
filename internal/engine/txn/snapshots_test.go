package txn

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/types"
)

// setClock is a clock that stands still at the time that the test sets.
// Other goroutines can read it while the test sets it.
type setClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *setClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *setClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// advance returns the function that moves c forward by d, for the fit of a
// batch or the wait of a query. The function moves c once, at its first call.
func (c *setClock) advance(d time.Duration) func() {
	var once sync.Once
	return func() { once.Do(func() { c.set(c.Now().Add(d)) }) }
}

// fill creates the table t with the columns id and s, and inserts the rows
// with the ids from 1 up to n, each with the string of its id.
func fill(t *testing.T, l *Leader, n int) {
	t.Helper()
	batch(t, l, step("CREATE TABLE t (id INT64, s STRING, PRIMARY KEY (id))"))
	var sql strings.Builder
	sql.WriteString("INSERT INTO t VALUES ")
	for id := 1; id <= n; id++ {
		if id > 1 {
			sql.WriteString(", ")
		}
		fmt.Fprintf(&sql, "(%d, '%d')", id, id)
	}
	batch(t, l, step(sql.String()))
}

// filled returns the first n rows of the table that fill makes.
func filled(n int) [][]types.Value {
	rows := make([][]types.Value, n)
	for i := range rows {
		rows[i] = row(i64(int64(i+1)), str(fmt.Sprint(i+1)))
	}
	return rows
}

// A batch that holds its snapshot up to the limit commits. A batch that
// holds it 1 ns longer fails with SNAPSHOT_EXPIRED at its commit, writes
// nothing, and does not run again, also when it only read. The clock moves
// in the fit of each batch, after its statements and before its commit.
func TestABatchThatHoldsItsSnapshotPastTheLimitFails(t *testing.T) {
	e := newEnv(t, true)
	metrics := &recordedMetrics{commits: map[string]int{}, conflicts: map[string]int{}}
	c := &setClock{now: t0}
	l, err := Start(t.Context(), Config{Log: e.log, Views: e.machine.Views(), Clock: c, Metrics: metrics})
	if err != nil {
		t.Fatal(err)
	}
	batch(t, l, step(createT))
	hold := func(d time.Duration) func([]exec.Result) error {
		move := c.advance(d)
		return func([]exec.Result) error {
			move()
			return nil
		}
	}
	if _, err := l.ExecuteTx(t.Context(), []Step{step("INSERT INTO t VALUES (1, 'a', NULL)")}, hold(snapshotHoldMax)); err != nil {
		t.Fatalf("a batch that held its snapshot for the limit = %v, want its commit", err)
	}
	committed := e.log.CommittedLSN()
	for _, sql := range []string{"INSERT INTO t VALUES (2, 'b', NULL)", "SELECT * FROM t"} {
		_, err := l.ExecuteTx(t.Context(), []Step{step(sql)}, hold(snapshotHoldMax+time.Nanosecond))
		wantReason(t, "a batch of "+sql+" that held its snapshot past the limit", err, reasons.SnapshotExpired)
	}
	if after := e.log.CommittedLSN(); after != committed {
		t.Errorf("the batches past the limit committed the entries up to LSN %d after LSN %d, want none", after, committed)
	}
	checkRows(t, "SELECT after the batches", query(t, l, "SELECT * FROM t"), [][]types.Value{row(i64(1), str("a"), types.Null())})
	metrics.mu.Lock()
	defer metrics.mu.Unlock()
	if metrics.commits[kindBatch] != 2 || len(metrics.conflicts) != 0 {
		t.Errorf("the metrics have %v commits and %v conflicts, want 2 commits of %s and no conflict", metrics.commits, metrics.conflicts, kindBatch)
	}
	if n := l.Snapshots().Len(); n != 0 {
		t.Errorf("%d snapshots live after the batches ended, want 0", n)
	}
}

// A scan of a transaction checks the limit of its snapshot again after
// each scanCheckKeys keys. The clock passes the limit during the scan, so
// the scan stops at the next check, and the later reads fail too. A scan
// whose clock stops at the limit reads every key.
func TestAScanStopsWhenItsTransactionPassesTheLimit(t *testing.T) {
	e := newEnv(t, true)
	const keys = 3 * scanCheckKeys
	effects := make([]statemachine.Effect, keys)
	for i := range effects {
		effects[i] = statemachine.TablePut{Key: fmt.Appendf(nil, "k%05d", i), Value: []byte("v")}
	}
	data, err := statemachine.EncodeEntry(statemachine.Entry{LeaderTime: t0, Effects: effects})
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
	c := &setClock{now: t0}
	l := e.start(t, c)
	for _, s := range []struct {
		name string
		held time.Duration
		// want is the number of the keys that the scan passes.
		want int
	}{
		{"for the limit", snapshotHoldMax, keys},
		{"past the limit", snapshotHoldMax + time.Nanosecond, scanCheckKeys},
	} {
		view, snap, err := l.snapshot(t.Context(), l.appended)
		if err != nil {
			t.Fatal(err)
		}
		tx := l.newTx(view, snap)
		move := c.advance(s.held)
		passed := 0
		err = tx.Scan([]byte("k"), []byte("l"), func(_, _ []byte) error {
			if passed++; passed == 10 {
				move()
			}
			return nil
		})
		if passed != s.want {
			t.Errorf("a scan that held its snapshot %s passed %d keys, want %d", s.name, passed, s.want)
		}
		if s.want < keys {
			wantReason(t, "the scan past the limit", err, reasons.SnapshotExpired)
			_, _, err := tx.Get([]byte("k00000"))
			wantReason(t, "a Get after the scan past the limit", err, reasons.SnapshotExpired)
		} else if err != nil {
			t.Errorf("the scan that held its snapshot %s = %v, want nil", s.name, err)
		}
		if err := tx.close(); err != nil {
			t.Error(err)
		}
	}
}

// A query reads its rows in chunks of keys and of bytes, and passes every
// row in the order of the result, as a batch reads them.
func TestAQueryPassesEveryRowAcrossTheChunksOfItsScan(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	const small = 2*queryChunkKeys + 10
	fill(t, l, small)
	// Each large row has more bytes than a chunk.
	large := strings.Repeat("x", queryChunkBytes+1)
	for id := small + 1; id <= small+3; id++ {
		batch(t, l, step("INSERT INTO t VALUES (?, ?)", i64(int64(id)), str(large)))
	}
	want := batch(t, l, step("SELECT * FROM t"))[0]
	got := query(t, l, "SELECT * FROM t")
	if len(got.Rows) != small+3 || !reflect.DeepEqual(got, want) {
		t.Errorf("the query passed %d rows, and the batch read %d rows; want the same %d rows", len(got.Rows), len(want.Rows), small+3)
	}
}

// A query checks the limit of its snapshot before each chunk that it reads.
// The clock passes the limit while the query passes the first row, so the
// query passes the rest of the first chunk, and then fails. A query whose
// clock stops at the limit passes every row.
func TestAQueryFailsAfterItsRowsWhenItHoldsItsSnapshotPastTheLimit(t *testing.T) {
	c := &setClock{now: t0}
	l := newEnv(t, true).start(t, c)
	const n = 3 * queryChunkKeys
	fill(t, l, n)
	rows := &queryRows{wait: c.advance(snapshotHoldMax)}
	if err := l.Query(t.Context(), "SELECT * FROM t", nil, rows); err != nil || !reflect.DeepEqual(rows.Rows, filled(n)) {
		t.Errorf("a query that held its snapshot for the limit = %v with %d rows, want every row of the %d", err, len(rows.Rows), n)
	}
	rows = &queryRows{wait: c.advance(snapshotHoldMax + time.Nanosecond)}
	err := l.Query(t.Context(), "SELECT * FROM t", nil, rows)
	wantReason(t, "a query that held its snapshot past the limit", err, reasons.SnapshotExpired)
	if !reflect.DeepEqual(rows.Rows, filled(queryChunkKeys)) {
		t.Errorf("the query past the limit passed %d rows, want the first %d rows of the result", len(rows.Rows), queryChunkKeys)
	}
	if got := l.Snapshots().Len(); got != 0 {
		t.Errorf("%d snapshots live after the queries ended, want 0", got)
	}
}

// A query waits in its first row, as for a client that does not read. A
// commit before the limit leaves its snapshot. After the clock passed the
// limit, the next commit ends the snapshot, although the query does not
// read. When the query goes on, it fails after the rows of the chunk that
// it read before.
func TestACommitEndsTheSnapshotOfAQueryThatWaitsPastTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &setClock{now: t0}
		l := newEnv(t, true).start(t, c)
		fill(t, l, 2*queryChunkKeys)
		reached, resume := make(chan struct{}), make(chan struct{})
		var once sync.Once
		rows := &queryRows{wait: func() {
			once.Do(func() {
				close(reached)
				<-resume
			})
		}}
		done := make(chan error, 1)
		go func() { done <- l.Query(t.Context(), "SELECT * FROM t", nil, rows) }()
		<-reached
		batch(t, l, step("INSERT INTO t VALUES (-1, 'before')"))
		if n := l.Snapshots().Len(); n != 1 {
			t.Fatalf("%d snapshots live after a commit before the limit of the query, want the snapshot of the query", n)
		}
		c.set(t0.Add(snapshotHoldMax + time.Nanosecond))
		batch(t, l, step("INSERT INTO t VALUES (-2, 'after')"))
		if n := l.Snapshots().Len(); n != 0 {
			t.Errorf("%d snapshots live after a commit past the limit of the query, want none", n)
		}
		close(resume)
		wantReason(t, "the query that waited past the limit", <-done, reasons.SnapshotExpired)
		if !reflect.DeepEqual(rows.Rows, filled(queryChunkKeys)) {
			t.Errorf("the query passed %d rows, want the first %d rows of the result", len(rows.Rows), queryChunkKeys)
		}
	})
}

// The age of the oldest live snapshot is the leader time since the leader
// took it. After the release of the oldest one, it is the age of the next
// one. With no live snapshot, it is 0.
func TestTheAgeOfTheOldestSnapshot(t *testing.T) {
	c := &setClock{now: t0}
	s := newSnapshots(c.Now)
	if got := s.OldestAge(); got != 0 {
		t.Errorf("the age with no snapshot = %s, want 0", got)
	}
	older := s.add(1, t0)
	c.set(t0.Add(time.Minute))
	newer := s.add(2, c.Now())
	c.set(t0.Add(4 * time.Minute))
	if got := s.OldestAge(); got != 4*time.Minute {
		t.Errorf("the age with two snapshots = %s, want 4m0s", got)
	}
	s.release(older)
	if got := s.OldestAge(); got != 3*time.Minute {
		t.Errorf("the age after the release of the older snapshot = %s, want 3m0s", got)
	}
	s.release(newer)
	if got := s.OldestAge(); got != 0 {
		t.Errorf("the age after the release of every snapshot = %s, want 0", got)
	}
}
