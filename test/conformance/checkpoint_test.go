package conformance

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"

	"github.com/osmiadb/osmia/internal/environment/clock"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/journal/wal"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/statemachine"
	"github.com/osmiadb/osmia/internal/testkit/testworkers"
)

// The server keeps the WAL in the directory wal of the data directory, and
// the State Machine in the directory state.
const (
	walDir   = "wal"
	stateDir = "state"
)

// checkpointEntries returns n entries. The first one starts the catalog, as
// the first start of a server does, so a server that starts on them appends
// no entry. Each other entry has one put and one event of a stream.
func checkpointEntries(t *testing.T, n int) [][]byte {
	t.Helper()
	mutations, err := catalog.Bootstrap()
	if err != nil {
		t.Fatalf("the mutations of the catalog: %v", err)
	}
	first, err := logentry.EncodeEntry(logentry.Entry{LeaderTime: time.Unix(1_700_000_000, 0), Mutations: mutations})
	if err != nil {
		t.Fatalf("encode the entry of the catalog: %v", err)
	}
	out := [][]byte{first}
	for i := range n - 1 {
		data, err := logentry.EncodeEntry(logentry.Entry{
			LeaderTime: time.Unix(int64(1_700_000_001+i), 0),
			Mutations: []logentry.Mutation{
				logentry.TablePut{Key: fmt.Appendf(nil, "k%03d", i), Value: fmt.Appendf(nil, "v%d", i)},
				logentry.StreamAppend{Stream: 1, Position: uint64(i), Events: [][]byte{fmt.Appendf(nil, "e%d", i)}},
			},
		})
		if err != nil {
			t.Fatalf("encode entry %d: %v", i+2, err)
		}
		out = append(out, data)
	}
	return out
}

// writeWAL commits the entries to the WAL of the data directory dir, as a
// server would before it stops with no time to apply them.
func writeWAL(t *testing.T, dir string, entries [][]byte) {
	t.Helper()
	l, err := wal.Open(vfs.OS{}, filepath.Join(dir, walDir), wal.Options{})
	if err != nil {
		t.Fatalf("open the WAL: %v", err)
	}
	var last logentry.LSN
	for _, e := range entries {
		if last, err = l.Append(t.Context(), e); err != nil {
			t.Fatalf("append an entry to the WAL: %v", err)
		}
	}
	if err := l.WaitCommitted(t.Context(), last); err != nil {
		t.Fatalf("wait for the commit of LSN %d: %v", last, err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("close the WAL: %v", err)
	}
}

// wantDigest returns the state digest of a State Machine that applied the
// entries.
func wantDigest(t *testing.T, entries [][]byte) statemachine.Digest {
	t.Helper()
	m, err := statemachine.Open(vfs.NewMem(), stateDir, statemachine.Options{Tables: kv.Options{Clock: clock.Real{}}})
	if err != nil {
		t.Fatalf("open a state machine in memory: %v", err)
	}
	for i, e := range entries {
		if err := m.Apply(logentry.LSN(i+1), e); err != nil {
			t.Fatalf("apply the entry at LSN %d: %v", i+1, err)
		}
	}
	d, err := m.Digest()
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("close the state machine: %v", err)
	}
	return d
}

// checkpointState checks that the data directory dir holds no checkpoint
// file and no snapshot file: the State Machine has only its two stores, and
// the WAL only its lock and its segments. It returns the LSN at which the
// State Machine starts, and its state digest.
func checkpointState(t *testing.T, dir string) (logentry.LSN, statemachine.Digest) {
	t.Helper()
	names, err := os.ReadDir(filepath.Join(dir, stateDir))
	if err != nil {
		t.Fatalf("list the state directory: %v", err)
	}
	var got []string
	for _, e := range names {
		got = append(got, e.Name())
	}
	if want := []string{"kv", "streams"}; !slices.Equal(got, want) {
		t.Fatalf("the state directory holds %v after the stop, want %v", got, want)
	}
	walSegments(t, dir)
	m, err := statemachine.Open(vfs.OS{}, filepath.Join(dir, stateDir), statemachine.Options{Tables: kv.Options{Clock: clock.Real{}}})
	if err != nil {
		t.Fatalf("open the state machine of the data directory: %v", err)
	}
	defer func() {
		if err := m.Close(); err != nil {
			t.Fatalf("close the state machine of the data directory: %v", err)
		}
	}()
	d, err := m.Digest()
	if err != nil {
		t.Fatalf("digest of the state machine of the data directory: %v", err)
	}
	return m.AppliedLSN(), d
}

// After SIGTERM, the server makes a checkpoint of the State Machine at the
// last committed entry, and passes its LSN to the WAL, so the WAL keeps only
// the segments after the checkpoint. The next server starts at the
// checkpoint, and has the same state.
func TestShutdownMakesACheckpoint(t *testing.T) {
	parallel(t)
	const n = 30
	dir := t.TempDir()
	entries := checkpointEntries(t, n)
	writeWAL(t, dir, entries)
	want := wantDigest(t, entries)

	for i := range 2 {
		s := startDiskServer(t, []string{"--data-dir", dir}, nil)
		stopDiskServer(t, s)
		lsn, got := checkpointState(t, dir)
		if lsn != n {
			t.Errorf("stop %d: the checkpoint is at LSN %d, want the last committed LSN %d", i+1, lsn, n)
		}
		if got != want {
			t.Errorf("stop %d: the state digest is %s, want %s", i+1, got, want)
		}
	}
	t.Logf("covers server_flag --data-dir")
}

// sceneCheckpointWritten is the scene of a checkpoint that the State Machine
// made durable.
const sceneCheckpointWritten = "checkpoint_written"

// startSmallIn starts the test-only osmia binary for the configuration cf,
// with the small thresholds of the test-only build, as startIn starts the
// release binary. It returns the server, and a function that returns how
// many checkpoints the server made.
func startSmallIn(t *testing.T, cf configuration) (*osmiaServer, func() float64) {
	t.Helper()
	s, ask := startSmallAskedIn(t, cf)
	return s, func() float64 {
		t.Helper()
		n, ok := ask(`{"op":"scene","name":"` + sceneCheckpointWritten + `"}`)["count"].(float64)
		if !ok {
			t.Fatalf("the count of the scene %s is not a number", sceneCheckpointWritten)
		}
		return n
	}
}

// startSmallAskedIn starts the test-only osmia binary for the configuration
// cf, with the small thresholds of the test-only build. It returns the
// server, and the function that sends a request on the control connection.
func startSmallAskedIn(t *testing.T, cf configuration) (*osmiaServer, func(req string) map[string]any) {
	t.Helper()
	args := []string{"--listen", listenAnyPort}
	dir := ""
	switch cf {
	case configInMemory:
		args = append(args, "--in-memory")
	case configSingleNode:
		dir = t.TempDir()
		args = append(args, "--data-dir", dir)
	case configHighAvailability:
		t.Fatalf("startSmallIn has no server for the configuration %q", cf)
	}
	p, ask := startAsked(t, args)
	ask(`{"op":"threshold","on":true}`)
	ask(`{"op":"resume"}`)
	s := awaitServer(t, p)
	s.dataDir = dir
	return s, ask
}

// walFiles returns the first LSN of each segment of the WAL of the data
// directory dir, and the first LSN of each new segment that is still under
// its temporary name. The WAL makes a new segment under the name of the
// segment with .tmp after it, and renames it when the segment is durable.
// walFiles fails the test when the WAL holds another file than its lock and
// these: the WAL keeps no copy of the state.
func walFiles(t *testing.T, dir string) (segments, unnamed []logentry.LSN) {
	t.Helper()
	names, err := os.ReadDir(filepath.Join(dir, walDir))
	if err != nil {
		t.Fatalf("list the WAL of the data directory: %v", err)
	}
	for _, e := range names {
		if e.Name() == "LOCK" {
			continue
		}
		name, temporary := strings.CutSuffix(e.Name(), ".tmp")
		digits, ok := strings.CutSuffix(name, ".wal")
		if !ok {
			t.Errorf("the WAL holds the file %s, which is neither its lock nor a segment", e.Name())
			continue
		}
		n, err := strconv.ParseUint(digits, 10, 64)
		if err != nil {
			t.Fatalf("the WAL segment %s has no LSN in its name: %v", e.Name(), err)
		}
		if temporary {
			unnamed = append(unnamed, logentry.LSN(n))
		} else {
			segments = append(segments, logentry.LSN(n))
		}
	}
	return segments, unnamed
}

// walSegments returns the first LSN of each segment of the WAL of the data
// directory dir. It fails the test when the WAL holds another file than its
// lock and its segments. A WAL that makes no segment holds no new segment
// under its temporary name.
func walSegments(t *testing.T, dir string) []logentry.LSN {
	t.Helper()
	segments, unnamed := walFiles(t, dir)
	for _, first := range unnamed {
		t.Errorf("the WAL holds the file %020d.wal.tmp, which is neither its lock nor a segment", first)
	}
	return segments
}

// killedWAL returns the first LSN of each segment of the WAL of the data
// directory dir after SIGKILL, and the first LSN of the new segment that is
// still under its temporary name, or 0. A kill while the WAL makes a segment
// leaves that file, and the next start removes it. The WAL makes one segment
// at a time, after its last segment, so it fails the test when the WAL holds
// two such files, or one before a segment.
func killedWAL(t *testing.T, dir string) ([]logentry.LSN, logentry.LSN) {
	t.Helper()
	segments, unnamed := walFiles(t, dir)
	switch {
	case len(unnamed) == 0:
		return segments, 0
	case len(unnamed) > 1:
		t.Errorf("the WAL holds the new segments at the LSNs %v under their temporary names after SIGKILL, want one at most", unnamed)
	case len(segments) > 0 && unnamed[0] <= segments[len(segments)-1]:
		t.Errorf("the WAL holds the new segment at LSN %d under its temporary name after SIGKILL, and the segments at the LSNs %v, want the new segment after the last one", unnamed[0], segments)
	}
	return segments, unnamed[0]
}

// The number of the batches of the checkpoint tests that insert rows into
// the table notes, and the size of the body of each row. With the small
// thresholds of the test-only build, the batches write several times the
// amount of WAL after which the server makes a checkpoint, and the table and
// the catalog write less than that amount.
const (
	noteBatches   = 16
	noteBodyBytes = 1 << 10
)

// noteRows returns the rows that the batches of the checkpoint tests insert.
func noteRows() []*osmiav1.Row {
	rows := make([]*osmiav1.Row, noteBatches)
	for i := range rows {
		rows[i] = noteRow(i)
	}
	return rows
}

// noteRow returns the row of the table notes with the id i, whose body has
// noteBodyBytes bytes.
func noteRow(i int) *osmiav1.Row {
	body := markerParameter + strings.Repeat("n", noteBodyBytes-len(markerParameter))
	return &osmiav1.Row{Values: []*osmiav1.Value{int64Value(int64(i)), stringValue(body)}}
}

// insertNote returns the batch that inserts row into the table notes.
func insertNote(row *osmiav1.Row) *osmiav1.ExecuteTxRequest {
	return &osmiav1.ExecuteTxRequest{Statements: []*osmiav1.SqlStep{{Sql: "INSERT INTO notes VALUES (?, ?)", Params: row.GetValues()}}}
}

// checkNotes fails the test when a Query of the table notes does not return
// the rows of noteRows.
func checkNotes(t *testing.T, what string, cl *client) {
	t.Helper()
	got, res := cl.query(t, &osmiav1.QueryRequest{Sql: "SELECT id, body FROM notes"})
	if got.code != 0 {
		t.Fatalf("%s = %v, want the rows", what, got)
	}
	if g, w := rowSet(t, res.GetRows()), rowSet(t, noteRows()); !slices.Equal(g, w) {
		t.Errorf("%s returned %d rows that are not the %d rows that the batches inserted", what, len(g), len(w))
	}
}

// A server that serves batches makes a checkpoint of the State Machine after
// a set amount of WAL, and not before. With a data directory, the WAL then
// drops the segments whose entries are all in the checkpoint. A server that
// starts after SIGKILL starts from the checkpoint, because the WAL no longer
// has the first entries, and reads every committed row. With --in-memory, the
// Journal in memory drops the entries up to the checkpoint, and the server
// reads every committed row.
func TestTheServerMakesACheckpointAfterASetAmountOfWAL(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			s, checkpoints := startSmallIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			if got := cl.executeTx(t, sqlBatch(createNotes)); got.code != 0 {
				t.Fatalf("ExecuteTx of CREATE TABLE = %v, want a response", got)
			}
			if n := checkpoints(); n != 0 {
				t.Errorf("the server made %v checkpoints before the set amount of WAL, want none", n)
			}
			for _, row := range noteRows() {
				if got := cl.executeTx(t, insertNote(row)); got.code != 0 {
					t.Fatalf("ExecuteTx of INSERT = %v, want a response", got)
				}
			}
			// The commit of a batch waits for the apply of its entry, and
			// the server applies no entry while it makes a checkpoint. So
			// each checkpoint before the apply of the last entry is done.
			if n := checkpoints(); n < 1 {
				t.Errorf("the server made %v checkpoints after %d batches of %d bytes, want at least 1", n, noteBatches, noteBodyBytes)
			}
			checkNotes(t, "a Query after the checkpoints", cl)
			if c.configuration != configSingleNode {
				return
			}

			// The checkpoint after the apply of the last entry can still run
			// after the commit of the last batch, so the test reads the WAL
			// only after SIGKILL. SIGKILL makes no checkpoint at the stop, so
			// the WAL dropped its first segments at the checkpoints while the
			// server ran.
			killOsmia(t, s)
			if firsts, _ := killedWAL(t, s.dataDir); len(firsts) == 0 || firsts[0] <= 1 {
				t.Errorf("the WAL segments start at the LSNs %v after SIGKILL, want the segments up to a checkpoint dropped", firsts)
			}
			next := startDiskServer(t, []string{"--data-dir", s.dataDir}, nil)
			checkNotes(t, "a Query after the restart", newClient(t, next, c.entryPoint))
		},
	})
}

// killOsmia ends the server s with SIGKILL, and waits until it exited.
func killOsmia(t *testing.T, s *osmiaServer) {
	t.Helper()
	if err := s.p.proc.Kill(); err != nil {
		t.Fatalf("kill osmia: %v", err)
	}
	if code := s.p.wait(t); code != -1 {
		t.Fatalf("osmia exited with %d after SIGKILL, want -1", code)
	}
}

// maxStalledSyncs is the most syncs that the test of a kill while the WAL
// makes a segment lets go before it finds the segment under its temporary
// name. With the small thresholds, the WAL makes a segment after a few
// batches of noteRow.
const maxStalledSyncs = 1000

// A kill while the WAL makes a new segment leaves the segment under its
// temporary name. The disk fault holds each sync. A worker commits batches,
// and the test lets the syncs go until the WAL holds that file: a checkpoint
// closed the last segment, or the last segment is full. The WAL syncs the new
// segment before it renames it, so the file stays while that sync waits. A
// pass of the fault lets every sync that waits go, so a segment that the WAL
// makes while the test reads the directory can go by, and the worker commits
// batches until the kill, so that the WAL makes more. Then SIGKILL ends the
// server. The next start removes the file, and reads every row whose batch
// committed.
//
// The batch that the kill ends changes from run to run, and the files do not
// depend on the entry point, so the scenario runs on one entry point.
func TestAKillWhileTheWALMakesASegmentLosesNoCommittedRow(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    []entryPoint{entryGRPC},
		configurations: []configuration{configSingleNode},
		run: func(t *testing.T, c combination) {
			s, ask := startSmallAskedIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			if got := cl.executeTx(t, sqlBatch(createNotes)); got.code != 0 {
				t.Fatalf("ExecuteTx of CREATE TABLE = %v, want a response", got)
			}
			stall := func(op string) {
				ask(`{"op":"` + op + `","kind":"disk","name":"` + faultStall + `"}`)
			}
			ask(`{"op":"fault","kind":"disk","name":"` + faultStall + `","on":true}`)
			// committed is the number of the batches that committed before
			// the kill. The kill ends the batch after them, whose outcome is
			// unknown. failed is the first error that the server answered.
			var (
				committed int
				failed    error
			)
			calls := testworkers.Start(1, func(int) error {
				for i := 0; ; i++ {
					_, err := cl.db.ExecuteTx(t.Context(), insertNote(noteRow(i)))
					if ce, ok := errors.AsType[*connect.Error](err); ok && ce.IsRemote() {
						failed = cmp.Or(failed, fmt.Errorf("the batch of the row %d: %w", i, err))
						continue
					}
					if err != nil {
						return nil
					}
					committed = i + 1
				}
			})
			made := false
			for range maxStalledSyncs {
				stall("stalled")
				if _, unnamed := walFiles(t, s.dataDir); len(unnamed) > 0 {
					made = true
					break
				}
				stall("pass")
			}
			killOsmia(t, s)
			if err := calls.Wait(); err != nil {
				t.Fatal(err)
			}
			if failed != nil {
				t.Errorf("the server answered an error before the kill: %v", failed)
			}
			if !made {
				t.Fatalf("the WAL made no segment while %d syncs went, want a segment of a checkpoint or of a full segment", maxStalledSyncs)
			}
			if _, unnamed := killedWAL(t, s.dataDir); unnamed == 0 {
				t.Errorf("the WAL holds no new segment under its temporary name after SIGKILL, want the segment that the kill stopped")
			}

			next := startDiskServer(t, []string{"--data-dir", s.dataDir}, nil)
			got, res := newClient(t, next, c.entryPoint).query(t, &osmiav1.QueryRequest{Sql: "SELECT id, body FROM notes"})
			if got.code != 0 {
				t.Fatalf("a Query after the restart = %v, want the rows", got)
			}
			rows := make([]*osmiav1.Row, committed+1)
			for i := range rows {
				rows[i] = noteRow(i)
			}
			if g := rowSet(t, res.GetRows()); !slices.Equal(g, rowSet(t, rows[:committed])) && !slices.Equal(g, rowSet(t, rows)) {
				t.Errorf("a Query after the restart returned %d rows, want the %d rows whose batches committed, and the row of the batch that the kill ended at most", len(g), committed)
			}
			// The start removed the new segment that the kill left.
			walSegments(t, s.dataDir)
		},
	})
}

// The amounts of the entries that a node applies between two checkpoints:
// in the release build, and with the small thresholds of the test-only
// build.
const (
	checkpointAmount      = 64 << 20
	smallCheckpointAmount = 4 << 10
)

// The name of the limit of the entries between two checkpoints, in the log
// lines that cover it.
const checkpointLimit = "チェックポイントの間に適用したエントリ"

// gauge returns the value of the gauge name of s, which has one series with
// no label. It fails the test when /metrics has no such series.
func gauge(t *testing.T, s *osmiaServer, name string) float64 {
	t.Helper()
	ms := endpointsScrape(t, s)[name].GetMetric()
	if len(ms) != 1 || ms[0].GetGauge() == nil {
		t.Fatalf("/metrics has %d series of %s, want one gauge", len(ms), name)
	}
	return ms[0].GetGauge().GetValue()
}

// The rows that the test of the metric of the checkpoint inserts. Each row
// has a body of pendingBodyBytes, so each entry is a small part of the amount
// of the test-only build. The entries of the first pendingUnderRows rows stay
// under the amount. The entries of pendingRows rows reach the amount once,
// some rows before the last one, and do not reach it a second time.
const (
	pendingBodyBytes = 256
	pendingUnderRows = 4
	pendingRows      = 20
)

// osmia_checkpoint_pending_wal_bytes gives the entries that the server
// applied after its last checkpoint. While it stays under the amount, the
// server makes no checkpoint. The commit that takes it to the amount makes
// one checkpoint, and the metric is then under the amount again.
//
// The commit of a batch waits until the State Machine applied its entry. The
// server counts the entry, and makes a checkpoint, after that apply and
// before it passes the next entry. So after a commit, the metric and the
// checkpoints count each entry before the one of the commit, and may not
// count that one yet. The test therefore does not look for the commit that
// reaches the amount. It commits a fixed number of batches, so that each
// entry point makes the same calls, and reads the metric and the checkpoints
// where a count that is one entry late gives the same answer.
func TestTheMetricOfTheCheckpointShowsTheEntriesSinceTheLastCheckpoint(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			s, checkpoints := startSmallIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			if got := cl.executeTx(t, sqlBatch(createNotes)); got.code != 0 {
				t.Fatalf("ExecuteTx of CREATE TABLE = %v, want a response", got)
			}
			const name = "osmia_checkpoint_pending_wal_bytes"
			body := strings.Repeat("n", pendingBodyBytes)
			first, prev := 0.0, 0.0
			for i := range pendingRows {
				req := &osmiav1.ExecuteTxRequest{Statements: []*osmiav1.SqlStep{sqlStep("INSERT INTO notes VALUES (?, ?)", int64Value(int64(i)), stringValue(body))}}
				if got := cl.executeTx(t, req); got.code != 0 {
					t.Fatalf("ExecuteTx of INSERT %d = %v, want a response", i, got)
				}
				if i >= pendingUnderRows {
					continue
				}
				// The metric is read before the count, so a checkpoint that
				// the count does not show did not lower the metric.
				pending := gauge(t, s, name)
				if n := checkpoints(); n != 0 || pending <= 0 || pending < prev || pending >= smallCheckpointAmount {
					t.Fatalf("after INSERT %d, %s = %v with %v checkpoints, want no checkpoint and a value from %v up to %d", i, name, pending, n, prev, smallCheckpointAmount)
				}
				if i == 0 {
					first = pending
				}
				prev = pending
			}
			if prev <= first {
				t.Fatalf("after %d commits, %s = %v, want more than %v, its value after the first commit", pendingUnderRows, name, prev, first)
			}
			pending := gauge(t, s, name)
			if n := checkpoints(); n != 1 || pending >= smallCheckpointAmount {
				t.Fatalf("after %d commits of %d bytes, %s = %v with %v checkpoints, want one checkpoint at %d bytes and a value under it", pendingRows, pendingBodyBytes, name, pending, n, smallCheckpointAmount)
			}
			t.Logf("covers metric " + name)
			t.Logf("covers limit/at " + checkpointLimit)
			t.Logf("covers limit/over " + checkpointLimit)
		},
	})
}

// In the release build, a batch whose writes are at their limit takes the
// entries after the last checkpoint over the amount by itself. After its
// commit and the commit of one more batch, the server made a checkpoint: the
// metric is under the amount, and the WAL no longer has the segment of the
// first entries.
func TestABatchAtTheLimitOfTheWritesMakesACheckpoint(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configSingleNode},
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			if got := cl.executeTx(t, sqlBatch(createWide())); got.code != 0 {
				t.Fatalf("CREATE TABLE wide = %v, want its result", got)
			}
			const name = "osmia_checkpoint_pending_wal_bytes"
			if pending := gauge(t, s, name); pending <= 0 || pending >= checkpointAmount {
				t.Fatalf("after CREATE TABLE, %s = %v, want a value under %d", name, pending, checkpointAmount)
			}
			if firsts := walSegments(t, s.dataDir); len(firsts) == 0 || firsts[0] != 1 {
				t.Fatalf("before the batch, the WAL segments start at the LSNs %v, want the first segment at LSN 1", firsts)
			}
			tab := stringKeyTable(t, wideNullColumns)
			ids := idsOfSize(t, "a", maxTxWriteBytes, func(id string) int {
				_, all := rowBytes(t, tab, id)
				return all
			})
			if got := cl.executeTx(t, sqlBatch(insertWide(ids))); got.code != 0 {
				t.Fatalf("a batch whose writes have %d bytes = %v, want its result", maxTxWriteBytes, got)
			}
			// The server makes the checkpoint after the apply of the entry,
			// and before it passes the next one, so the commit of the next
			// batch waits for the checkpoint.
			if got := cl.executeTx(t, sqlBatch(insertWide([]string{"b"}))); got.code != 0 {
				t.Fatalf("a batch after the batch at the limit = %v, want its result", got)
			}
			if pending := gauge(t, s, name); pending >= checkpointAmount {
				t.Errorf("after the batch, %s = %v, want a value under %d", name, pending, checkpointAmount)
			}
			firsts := walSegments(t, s.dataDir)
			if len(firsts) == 0 || firsts[0] <= 1 {
				t.Errorf("the WAL segments start at the LSNs %v after the batch, want the segments up to the checkpoint dropped", firsts)
			}
			t.Logf("covers metric " + name)
		},
	})
}
