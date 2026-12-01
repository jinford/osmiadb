package conformance

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"

	"github.com/osmiadb/osmia/internal/loglayer/wal"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/vfs"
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
	effects, err := catalog.Bootstrap()
	if err != nil {
		t.Fatalf("the effects of the catalog: %v", err)
	}
	first, err := statemachine.EncodeEntry(statemachine.Entry{LeaderTime: time.Unix(1_700_000_000, 0), Effects: effects})
	if err != nil {
		t.Fatalf("encode the entry of the catalog: %v", err)
	}
	out := [][]byte{first}
	for i := range n - 1 {
		data, err := statemachine.EncodeEntry(statemachine.Entry{
			LeaderTime: time.Unix(int64(1_700_000_001+i), 0),
			Effects: []statemachine.Effect{
				statemachine.TablePut{Key: fmt.Appendf(nil, "k%03d", i), Value: fmt.Appendf(nil, "v%d", i)},
				statemachine.StreamAppend{Stream: 1, Position: uint64(i), Events: [][]byte{fmt.Appendf(nil, "e%d", i)}},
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
	var last statemachine.LSN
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
	m, err := statemachine.Open(vfs.NewMem(), stateDir, statemachine.Options{})
	if err != nil {
		t.Fatalf("open a state machine in memory: %v", err)
	}
	for i, e := range entries {
		if err := m.Apply(statemachine.LSN(i+1), e); err != nil {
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

// checkpointState checks that the data directory dir has the checkpoint
// file of the State Machine and the snapshot file of the WAL. It returns the
// LSN at which the State Machine starts, and its state digest.
func checkpointState(t *testing.T, dir string) (statemachine.LSN, statemachine.Digest) {
	t.Helper()
	for _, name := range []string{filepath.Join(stateDir, "checkpoint.meta"), filepath.Join(walDir, "snapshot")} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("the data directory has no %s after the stop: %v", name, err)
		}
	}
	m, err := statemachine.Open(vfs.OS{}, filepath.Join(dir, stateDir), statemachine.Options{})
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
// last committed entry, and saves its snapshot in the WAL, so the WAL keeps
// only the segments after the checkpoint. The next server starts at the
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

// sceneCheckpointWritten is the scene of a checkpoint file that the State
// Machine made durable.
const sceneCheckpointWritten = "checkpoint_written"

// startSmallIn starts the test-only osmia binary for the configuration cf,
// with the small thresholds of the test-only build, as startIn starts the
// release binary. It returns the server, and a function that returns how
// many checkpoints the server made.
func startSmallIn(t *testing.T, cf configuration) (*osmiaServer, func() float64) {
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
	return s, func() float64 {
		t.Helper()
		n, ok := ask(`{"op":"scene","name":"` + sceneCheckpointWritten + `"}`)["count"].(float64)
		if !ok {
			t.Fatalf("the count of the scene %s is not a number", sceneCheckpointWritten)
		}
		return n
	}
}

// walSegments returns the first LSN of each segment of the WAL of the data
// directory dir, and whether the WAL has a snapshot file.
func walSegments(t *testing.T, dir string) ([]statemachine.LSN, bool) {
	t.Helper()
	names, err := os.ReadDir(filepath.Join(dir, walDir))
	if err != nil {
		t.Fatalf("list the WAL of the data directory: %v", err)
	}
	var firsts []statemachine.LSN
	snapshot := false
	for _, e := range names {
		if e.Name() == "snapshot" {
			snapshot = true
		}
		if digits, ok := strings.CutSuffix(e.Name(), ".wal"); ok {
			n, err := strconv.ParseUint(digits, 10, 64)
			if err != nil {
				t.Fatalf("the WAL segment %s has no LSN in its name: %v", e.Name(), err)
			}
			firsts = append(firsts, statemachine.LSN(n))
		}
	}
	return firsts, snapshot
}

// The table of the checkpoint tests, and the number of the batches that
// insert its rows. Each batch inserts one row of about 1 KiB. With the small
// thresholds of the test-only build, the batches write several times the
// amount of WAL after which the server makes a checkpoint, and the table and
// the catalog write less than that amount.
const (
	createNotes   = "CREATE TABLE notes (id INT64, body STRING, PRIMARY KEY (id))"
	noteBatches   = 16
	noteBodyBytes = 1 << 10
)

// noteRows returns the rows that the batches of the checkpoint tests insert.
func noteRows() []*osmiav1.Row {
	rows := make([]*osmiav1.Row, noteBatches)
	for i := range rows {
		body := markerParameter + strings.Repeat("n", noteBodyBytes-len(markerParameter))
		rows[i] = &osmiav1.Row{Values: []*osmiav1.Value{int64Value(int64(i)), stringValue(body)}}
	}
	return rows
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
// keeps a snapshot, and drops the segments whose entries are all in the
// checkpoint. A server that starts after SIGKILL starts from the checkpoint,
// because the WAL no longer has the first entries, and reads every committed
// row. With --in-memory, the Log Layer in memory drops the entries up to the
// checkpoint, and the server reads every committed row.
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
				req := &osmiav1.ExecuteTxRequest{Statements: []*osmiav1.SqlStep{{Sql: "INSERT INTO notes VALUES (?, ?)", Params: row.GetValues()}}}
				if got := cl.executeTx(t, req); got.code != 0 {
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

			firsts, snapshot := walSegments(t, s.dataDir)
			if !snapshot {
				t.Errorf("the WAL has no snapshot file after the checkpoints")
			}
			if len(firsts) == 0 || firsts[0] <= 1 {
				t.Errorf("the WAL segments start at the LSNs %v, want the segments up to a checkpoint dropped", firsts)
			}
			// SIGKILL leaves no checkpoint at the stop.
			if err := s.p.proc.Kill(); err != nil {
				t.Fatalf("kill osmia: %v", err)
			}
			if code := s.p.wait(t); code != -1 {
				t.Fatalf("osmia exited with %d after SIGKILL, want -1", code)
			}
			if after, _ := walSegments(t, s.dataDir); !slices.Equal(after, firsts) {
				t.Errorf("the WAL segments start at the LSNs %v after SIGKILL, want %v", after, firsts)
			}
			next := startDiskServer(t, []string{"--data-dir", s.dataDir}, nil)
			checkNotes(t, "a Query after the restart", newClient(t, next, c.entryPoint))
		},
	})
}
