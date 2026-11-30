// Package boundary holds the boundary tests. They check, in the process, the
// promises that a Log Layer keeps toward the State Machine. They call the Log
// Layer through the interface loglayer.Log, and they stand in for the State
// Machine with a recorder. Each test runs on every Log Layer of logLayers, so
// that one Log Layer can replace another.
package boundary_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/loglayer/logtest"
	"github.com/osmiadb/osmia/internal/loglayer/mem"
	"github.com/osmiadb/osmia/internal/loglayer/raftproto"
	"github.com/osmiadb/osmia/internal/loglayer/wal"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/vfs"
)

// logLayer is a Log Layer that the boundary tests run on.
type logLayer struct {
	name string
	// open returns a new Log Layer with no entries.
	open func(t *testing.T) loglayer.Log
	// restart closes l, opens the Log Layer again on what l stored, and
	// returns it. It is nil for a Log Layer that keeps nothing across a
	// restart.
	restart func(t *testing.T, l loglayer.Log) loglayer.Log
}

// logLayers are the Log Layers that the boundary tests run on.
var logLayers = []logLayer{{
	name: "mem",
	open: func(*testing.T) loglayer.Log { return mem.New() },
}, {
	name: "wal",
	open: func(t *testing.T) loglayer.Log {
		return openWAL(t, filepath.Join(t.TempDir(), "wal"))
	},
	restart: func(t *testing.T, l loglayer.Log) loglayer.Log {
		dir, ok := walDirs.Load(l)
		if !ok {
			t.Fatalf("restart of a log layer that openWAL did not open")
		}
		if err := l.Close(); err != nil {
			t.Fatalf("Close before the restart: %v", err)
		}
		next := openWAL(t, dir.(string))
		t.Cleanup(func() {
			if err := next.Close(); err != nil && !errors.Is(err, loglayer.ErrClosed) {
				t.Errorf("Close after the restart: %v", err)
			}
		})
		return next
	},
}, {
	// raft is node 1 of a cluster of 3 nodes of the prototype on Raft.
	// Node 1 is the leader.
	name: "raft",
	open: func(t *testing.T) loglayer.Log { return newRaftCluster(t).Node(1) },
	// restart stops every node of the cluster, opens each again on its
	// storage, and makes node 1 the leader again. The tests call Append
	// right after the restart, and only the leader takes entries.
	restart: func(t *testing.T, l loglayer.Log) loglayer.Log {
		c, ok := raftClusters.Load(l)
		if !ok {
			t.Fatalf("restart of a log layer that newRaftCluster did not open")
		}
		return restartRaftCluster(t, c.(*raftproto.Cluster))
	},
}}

// raftClusters holds the cluster of each node that newRaftCluster opened.
var raftClusters sync.Map

// newRaftCluster opens a cluster of 3 nodes of the prototype on Raft, with
// node 1 the leader, and closes it at the end of the test.
func newRaftCluster(t *testing.T) *raftproto.Cluster {
	t.Helper()
	c, err := raftproto.NewCluster(3)
	if err != nil {
		t.Fatalf("open a cluster of 3 nodes: %v", err)
	}
	t.Cleanup(c.Close)
	raftClusters.Store(c.Node(1), c)
	return c
}

// restartRaftCluster closes every node of c, opens each again, and makes
// node 1 the leader. It returns node 1.
func restartRaftCluster(t *testing.T, c *raftproto.Cluster) *raftproto.Node {
	t.Helper()
	for id := uint64(1); id <= 3; id++ {
		if err := c.Node(id).Close(); err != nil && !errors.Is(err, loglayer.ErrClosed) {
			t.Fatalf("Close of node %d before the restart: %v", id, err)
		}
	}
	for id := uint64(1); id <= 3; id++ {
		if _, err := c.Restart(id); err != nil {
			t.Fatalf("restart node %d: %v", id, err)
		}
	}
	if err := c.Campaign(1); err != nil {
		t.Fatal(err)
	}
	n := c.Node(1)
	raftClusters.Store(n, c)
	return n
}

// walSegmentSize is the segment size of the WAL in the boundary tests. It is
// small, so that the tests cross segments, and SaveSnapshot removes some.
const walSegmentSize = 128

// walDirs holds the directory of each WAL that openWAL opened.
var walDirs sync.Map

// openWAL opens the WAL in dir on the disk of the operating system.
func openWAL(t *testing.T, dir string) loglayer.Log {
	t.Helper()
	l, err := wal.Open(vfs.OS{}, dir, wal.Options{SegmentSize: walSegmentSize})
	if err != nil {
		t.Fatalf("open the WAL in %s: %v", dir, err)
	}
	walDirs.Store(l, dir)
	return l
}

// forEachLogLayer runs f on each Log Layer, in a subtest with the name of the
// Log Layer.
func forEachLogLayer(t *testing.T, f func(t *testing.T, ll logLayer)) {
	t.Helper()
	for _, ll := range logLayers {
		t.Run(ll.name, func(t *testing.T) { f(t, ll) })
	}
}

// openLog opens the Log Layer, and closes it at the end of the test.
func (ll logLayer) openLog(t *testing.T) loglayer.Log {
	t.Helper()
	l := ll.open(t)
	t.Cleanup(func() {
		if err := l.Close(); err != nil && !errors.Is(err, loglayer.ErrClosed) {
			t.Errorf("Close: %v", err)
		}
	})
	return l
}

func payload(i int) []byte { return fmt.Appendf(nil, "entry %d", i) }

func mustAppend(t *testing.T, l loglayer.Log, data []byte) statemachine.LSN {
	t.Helper()
	lsn, err := l.Append(t.Context(), data)
	if err != nil {
		t.Fatalf("Append(%q): %v", data, err)
	}
	return lsn
}

// appendCommitted appends the entries, and waits until each is committed.
func appendCommitted(t *testing.T, l loglayer.Log, entries ...[]byte) {
	t.Helper()
	for _, data := range entries {
		lsn := mustAppend(t, l, data)
		if err := l.WaitCommitted(t.Context(), lsn); err != nil {
			t.Fatalf("WaitCommitted(%d): %v", lsn, err)
		}
	}
}

// payloads returns payload(from) to payload(to).
func payloads(from, to int) [][]byte {
	var out [][]byte
	for i := from; i <= to; i++ {
		out = append(out, payload(i))
	}
	return out
}

// event is one call of the Log Layer to the State Machine.
type event struct {
	restore bool
	// lsn is the LSN of the entry, or of the snapshot.
	lsn statemachine.LSN
	// data is the data of the entry, or of the snapshot.
	data []byte
}

func (e event) String() string {
	if e.restore {
		return fmt.Sprintf("Restore(LSN %d, %q)", e.lsn, e.data)
	}
	return fmt.Sprintf("Apply(LSN %d, %q)", e.lsn, e.data)
}

func applied(lsn statemachine.LSN, data []byte) event { return event{lsn: lsn, data: data} }

func restored(lsn statemachine.LSN, data []byte) event {
	return event{restore: true, lsn: lsn, data: data}
}

// appliedFrom returns the events of Apply for the entries from LSN first,
// with the data of entries in order.
func appliedFrom(first statemachine.LSN, entries [][]byte) []event {
	var out []event
	for i, data := range entries {
		out = append(out, applied(first+statemachine.LSN(i), data))
	}
	return out
}

// recorder stands in for the State Machine. It records each call, and
// reports a call that breaks a promise of the Log Layer: an entry that is not
// the one after the last, and an entry that is not committed.
type recorder struct {
	t   *testing.T
	log loglayer.Log
	// failAt makes Apply of the entry at this LSN fail, once, when it is not
	// 0.
	failAt statemachine.LSN

	mu      sync.Mutex
	applied statemachine.LSN
	events  []event
}

// errApply is the error of Apply at failAt.
var errApply = errors.New("the recorder fails the entry on purpose")

// newRecorder returns a recorder whose state has the entries up to LSN
// applied.
func newRecorder(t *testing.T, l loglayer.Log, applied statemachine.LSN) *recorder {
	return &recorder{t: t, log: l, applied: applied}
}

func (r *recorder) AppliedLSN() statemachine.LSN {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.applied
}

func (r *recorder) Restore(s statemachine.Snapshot) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, restored(s.LSN, bytes.Clone(s.Data)))
	r.applied = s.LSN
	return nil
}

func (r *recorder) Apply(lsn statemachine.LSN, data []byte) error {
	// The Log Layer holds no lock while it calls the State Machine, so this
	// call does not wait.
	committed := r.log.CommittedLSN()
	r.mu.Lock()
	defer r.mu.Unlock()
	if lsn != r.applied+1 {
		r.t.Errorf("the log layer passed the entry at LSN %d after the entry at LSN %d, want the entry at LSN %d", lsn, r.applied, r.applied+1)
	}
	if lsn > committed {
		r.t.Errorf("the log layer passed the entry at LSN %d, and the last committed LSN is %d", lsn, committed)
	}
	if lsn == r.failAt {
		r.failAt = 0
		return errApply
	}
	r.events = append(r.events, applied(lsn, bytes.Clone(data)))
	r.applied = lsn
	return nil
}

// calls returns the events so far.
func (r *recorder) calls() []event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]event(nil), r.events...)
}

// run is one call of Run in its own goroutine.
type run struct{ *logtest.Run }

// start calls l.Run(ctx, r) in a new goroutine. The test ends the call at
// its end, when it did not stop it.
func start(t *testing.T, l loglayer.Log, r *recorder) run {
	t.Helper()
	ru := run{logtest.Start(t.Context(), l, r)}
	t.Cleanup(func() {
		if err := ru.Stop(); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, loglayer.ErrClosed) {
			t.Errorf("Run: %v", err)
		}
	})
	return ru
}

// stopCanceled stops the run, and fails the test unless Run returned the
// error of its context.
func (ru run) stopCanceled(t *testing.T) {
	t.Helper()
	if err := ru.Stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v after its context ended, want %v", err, context.Canceled)
	}
}

// wait waits until the state machine of the run has the entries up to LSN
// lsn. It fails the test when Run returns before that, or after 30 seconds.
func (ru run) wait(t *testing.T, lsn statemachine.LSN) {
	t.Helper()
	if err := ru.WaitApplied(t.Context(), lsn); err != nil {
		t.Fatal(err)
	}
}

// checkEvents fails the test when the recorder did not get want.
func (r *recorder) checkEvents(t *testing.T, want []event) {
	t.Helper()
	got := r.calls()
	if len(got) != len(want) {
		t.Fatalf("the state machine got %d calls, want %d:\ngot  %v\nwant %v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i].restore != want[i].restore || got[i].lsn != want[i].lsn || !bytes.Equal(got[i].data, want[i].data) {
			t.Fatalf("call %d of the state machine is %v, want %v:\ngot  %v\nwant %v", i, got[i], want[i], got, want)
		}
	}
}
