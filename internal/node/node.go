// Package node is the node. It puts the responsibilities together: the
// Journal, Storage, and the leader, which runs the Adjudicator and the Query
// Processor. It starts them, holds the role, and stops them.
//
// A node touches no state of the whole process. Its owner gives it the disk,
// the clock, the registry of the metrics, and the function that stops the
// owner after a failure. So one process can hold several nodes, as a test
// does.
//
// # Start
//
// Open opens the Journal and Storage. Storage starts at the root of its
// durable state: the applied record of the KV Store names the LSN of the
// state, and the State Machine cuts every other store back to that LSN. Then
// the node passes the entries of the Journal after that LSN to the State
// Machine, each when it commits. Lead waits until the State Machine applied
// every entry that the Journal committed, and starts the leader. A start
// after a restart, after a restore, and on a new replica differ only in where
// the state at the first LSN comes from: the local disk, a backup, or the
// leader. Only the local disk is built.
//
// # Checkpoints
//
// After each Options.CheckpointAmount bytes of entries that the State
// Machine applied, the node makes a checkpoint: the State Machine flushes
// the KV Store, which syncs the Stream Store before it writes. Then the node
// passes the LSN of the checkpoint to the Journal, which can drop the entries
// up to it. The Journal receives no copy of the state. The KV Store also
// flushes by itself, and each of those flushes syncs the Stream Store first
// too, so every flush leaves every store at one LSN after a crash.
//
// The node also makes a checkpoint checkpointTime after the State Machine
// applied the first entry after the last checkpoint, however small the
// amount of entries is. An entry that the Journal committed before a
// checkpoint and that the checkpoint does not hold counts as applied at the
// end of that checkpoint. So the checkpoints are at most checkpointTime apart
// while entries come. The CommitLog rotates its last segment at a checkpoint
// that holds an entry of it, so it keeps no segment for more than twice
// checkpointTime after the apply of an entry of the segment. Twice
// checkpointTime is one hour: the bound of the time for which deleted data
// stays in the CommitLog.
//
// # Role
//
// The node of the single-node configuration has no election. It is the
// leader of one term, from Lead until Close. While it leads, it runs the
// removal of the expired records of the idempotency keys of the Query
// Processor.
package node

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/osmiadb/osmia/internal/adjudicator"
	"github.com/osmiadb/osmia/internal/environment/clock"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/format/shardmap"
	"github.com/osmiadb/osmia/internal/gen/defs/serverflags"
	"github.com/osmiadb/osmia/internal/journal"
	"github.com/osmiadb/osmia/internal/journal/commitlog"
	"github.com/osmiadb/osmia/internal/metrics"
	"github.com/osmiadb/osmia/internal/process/halt"
	"github.com/osmiadb/osmia/internal/queryprocessor"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/sysview"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/statemachine"
	"github.com/osmiadb/osmia/internal/testkit/testport"
)

// DefaultShardID is the shard identifier used by a single-shard node on the
// node-shared CommitLog.
const DefaultShardID = shardmap.GlobalID

// The directories in the data directory.
const (
	// WALDir holds the WAL Journal.
	WALDir = "wal"
	// StateDir holds the KV Store and the Stream Store of the State
	// Machine.
	StateDir = "state"
)

// The amount of entries after which the node makes a checkpoint while it
// runs: the sum of the sizes of the entries that the State Machine applied
// after the last checkpoint that the node made, or after Open.
//
// The amount is the size of a segment of the WAL, in each build. So the WAL
// keeps about two segments, and a start after a crash applies about this
// amount of entries again.
const (
	checkpointAmount = 64 << 20
	// smallCheckpointAmount is the amount with the small thresholds of the
	// test-only build.
	smallCheckpointAmount = 4 << 10
)

// checkpointTime is the longest time from the apply of the first entry after
// a checkpoint to the next checkpoint.
const checkpointTime = 30 * time.Minute

// Options are the settings of a node.
type Options struct {
	// FS is the disk of the data directory Dir. Open makes the directory
	// when it does not exist. With InMemory, the node keeps its data in
	// memory, and does not use FS and Dir.
	FS       vfs.FS
	Dir      string
	InMemory bool
	// Clock is the clock of the leader and of the KV Store.
	Clock clock.Clock
	// Metrics is the registry in which the node records its metrics.
	Metrics *metrics.Registry
	// Stop is the function that the node calls when it finds a case where
	// its owner stops: a write that could not be made durable, committed
	// data that could not be read correctly, or a State Machine that
	// refuses a committed entry. The node calls it once for each such
	// failure, also from the goroutine of the KV Store, and returns its
	// error. A server passes a function that stops the process.
	Stop func(ctx context.Context, err error) error
	// CheckpointAmount is the amount of entries, in bytes, after which the
	// node makes a checkpoint. 0 means the amount of the build.
	CheckpointAmount int64
	// SegmentSize is the segment size of the WAL. 0 means the size of the
	// build.
	SegmentSize int64
	// MemoryBudget is the memory that the owner gives the KV Store of the
	// node, in bytes. The node passes it to the KV Store, and reads no
	// memory limit of the process. 0 means no budget.
	MemoryBudget int64
	// MemoryLimit is the memory limit of the Go runtime that the owner set,
	// in bytes, which system.server shows. 0 and math.MaxInt64 mean no
	// limit.
	MemoryLimit int64
}

// Node is a node. Open returns it.
type Node struct {
	commitLog *commitlog.CommitLog
	journal   journal.Log
	machine   *statemachine.Machine
	// durable is true when the node keeps its data on a disk.
	durable bool
	// amount is the amount of entries, in bytes, after which the node makes
	// a checkpoint.
	amount int64
	// stopRun ends the Run of the Journal.
	stopRun context.CancelFunc
	// ran receives the error with which Run of the Journal returned.
	ran chan error
	// failed receives the error of the stop when Run ends before Close.
	failed chan error
	// leader is the Query Processor of the leader that Lead started, or
	// nil.
	leader *queryprocessor.Processor
	// stopRemoval ends the removal of the expired records of the
	// idempotency keys of the leader, and removed is closed when it ended.
	// Both are nil until Lead started the leader.
	stopRemoval context.CancelFunc
	removed     chan struct{}
	o           Options
	// dueSet gets a value when due changes from the zero time, to wake the
	// goroutine of the time. It holds one value at most.
	dueSet chan struct{}
	// timed is closed when the goroutine of the time returns.
	timed chan struct{}

	// applyMu lets one goroutine at a time apply an entry to the State
	// Machine or make a checkpoint: the goroutine of Run, the goroutine of
	// the time, and Close. It guards the fields below. The metric of the
	// checkpoint reads unsaved at any time.
	applyMu sync.Mutex
	// saved is the LSN of the last checkpoint that the Journal got: the LSN
	// of the State Machine at Open, or of the last checkpoint that the node
	// made.
	saved logentry.LSN
	// unsaved is the sum of the sizes of the entries that the State Machine
	// applied after the last checkpoint that the node made, or after Open.
	unsaved atomic.Int64
	// due is the time of the next checkpoint, or the zero time when no
	// entry after the last checkpoint is applied or committed.
	due time.Time
}

// Open opens the Journal and Storage of the node, and starts to pass the
// committed entries of the Journal to the State Machine.
//
// The Journal stops the owner through o.Stop when it could not make a write
// durable, when it could not read committed data correctly, and when the
// State Machine refuses a committed entry. The KV Store writes its data in
// its own goroutine, and calls o.Stop when that goroutine meets a failure.
// So the stop does not wait for the next entry. Open itself returns each
// failure, and halt.Fatal tells the failures after which the owner stops.
func Open(o Options) (*Node, error) {
	if o.CheckpointAmount <= 0 {
		o.CheckpointAmount = testport.Threshold(checkpointAmount, smallCheckpointAmount)
	}
	// Stop returns the error of the stop. The goroutine of the KV Store has
	// no caller that could get it.
	opts := statemachine.Options{Tables: kv.Options{OnBroken: func(err error) { _ = o.Stop(context.Background(), err) }, Clock: o.Clock, MemoryBudget: o.MemoryBudget}}
	if o.InMemory {
		m, err := statemachine.Open(vfs.NewMem(), StateDir, opts)
		if err != nil {
			return nil, fmt.Errorf("open the state machine in memory: %w", err)
		}
		cl := commitlog.OpenMem()
		sl, err := cl.Shard(DefaultShardID)
		if err != nil {
			return nil, errors.Join(err, cl.Close(), m.Close())
		}
		return start(cl, StopOnFailure(sl, o.Stop), m, false, o), nil
	}
	if err := makeDataDir(o.FS, o.Dir); err != nil {
		return nil, err
	}
	cl, err := commitlog.Open(o.FS, filepath.Join(o.Dir, WALDir), commitlog.Options{
		SegmentSize: o.SegmentSize,
		Clock:       o.Clock,
		Metrics:     o.Metrics,
	})
	if err != nil {
		return nil, fmt.Errorf("open the data directory %s (%s): %w", o.Dir, serverflags.DataDir.Name(), err)
	}
	sl, err := cl.Shard(DefaultShardID)
	if err != nil {
		err = fmt.Errorf("open the data directory %s (%s): %w", o.Dir, serverflags.DataDir.Name(), err)
		if cerr := cl.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the CommitLog: %w", cerr))
		}
		return nil, err
	}
	m, err := statemachine.Open(o.FS, filepath.Join(o.Dir, StateDir), opts)
	if err != nil {
		err = fmt.Errorf("open the data directory %s (%s): %w", o.Dir, serverflags.DataDir.Name(), err)
		if cerr := sl.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the shard log: %w", cerr))
		}
		if cerr := cl.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the CommitLog: %w", cerr))
		}
		return nil, err
	}
	return start(cl, StopOnFailure(sl, o.Stop), m, true, o), nil
}

// start starts to pass the committed entries of l to m, and to make a
// checkpoint after each amount of entries, and at the time of the next
// checkpoint. When Run of l ends before Close, l has stopped the owner, and
// failed receives the error of that stop.
func start(cl *commitlog.CommitLog, l journal.Log, m *statemachine.Machine, durable bool, o Options) *Node {
	ctx, stopRun := context.WithCancel(context.Background())
	n := &Node{commitLog: cl, journal: l, machine: m, durable: durable, amount: o.CheckpointAmount, stopRun: stopRun, ran: make(chan error, 1), failed: make(chan error, 1), o: o, saved: m.AppliedLSN(), dueSet: make(chan struct{}, 1), timed: make(chan struct{})}
	if o.Metrics != nil {
		tables, _ := m.Layers()
		o.Metrics.ObserveStorage(storageStats(tables))
		o.Metrics.ObserveCheckpoint(n.pending)
	}
	go func() {
		err := l.Run(ctx, applier{n})
		if ctx.Err() == nil {
			n.failed <- err
		}
		n.ran <- err
	}()
	go n.keepTime(ctx)
	return n
}

// keepTime makes a checkpoint at each time of the next checkpoint, until ctx
// ends. When a checkpoint fails, it stops the owner with the error, and
// returns.
func (n *Node) keepTime(ctx context.Context) {
	defer close(n.timed)
	for {
		n.applyMu.Lock()
		due := n.due
		n.applyMu.Unlock()
		if !n.wait(ctx, due) {
			return
		}
		if err := n.checkpointIfDue(); err != nil {
			// Stop returns the error of the stop. This goroutine has no
			// caller that could get it.
			_ = n.o.Stop(context.WithoutCancel(ctx), err)
			return
		}
	}
}

// wait waits until the time due passes, until due changes from the zero
// time, or until ctx ends. A zero due never passes. It reports false when ctx
// ended.
func (n *Node) wait(ctx context.Context, due time.Time) bool {
	var at <-chan time.Time
	if !due.IsZero() {
		t := clock.NewTimer(n.o.Clock, due.Sub(n.o.Clock.Now()))
		defer t.Stop()
		at = t.C()
	}
	select {
	case <-ctx.Done():
		return false
	case <-n.dueSet:
	case <-at:
	}
	return true
}

// checkpointIfDue makes a checkpoint when the time of the next checkpoint
// has come.
func (n *Node) checkpointIfDue() error {
	n.applyMu.Lock()
	defer n.applyMu.Unlock()
	if n.due.IsZero() || n.o.Clock.Now().Before(n.due) {
		return nil
	}
	return n.checkpoint()
}

// Failed receives the error of the stop that the node made, when the
// Journal stopped passing entries before Close.
func (n *Node) Failed() <-chan error { return n.failed }

// Lead waits until the State Machine applied every entry that the Journal
// committed, and starts the leader of the term on it: a new Adjudicator,
// whose history starts at the last committed entry, and the Query Processor
// on it. Both record their metrics in the registry of the node. A long wait
// is the replay of the WAL after a start.
//
// Lead fails with the error of ctx when ctx ends first, and with the error
// of the stop when the node stops its owner first. Lead starts one leader.
func (n *Node) Lead(ctx context.Context) (*queryprocessor.Processor, error) {
	if n.leader != nil {
		return nil, errors.New("the node leads already")
	}
	views := n.machine.Views()
	select {
	case <-views.Wait(n.journal.CommittedLSN()):
	case err := <-n.failed:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	state := stateViews{views}
	highest, err := queryprocessor.HighestObjectID(state)
	if err != nil {
		return nil, err
	}
	var (
		adjMetrics adjudicator.Metrics
		qpMetrics  queryprocessor.Metrics
	)
	if n.o.Metrics != nil {
		adjMetrics, qpMetrics = n.o.Metrics, n.o.Metrics
	}
	adj := adjudicator.Start(adjudicator.Config{
		Journal:    n.journal,
		Closed:     journal.ErrClosed,
		Clock:      n.o.Clock,
		LeaderTime: views.LeaderTime(),
		Floor:      n.journal.CommittedLSN(),
		ObjectIDs:  highest,
		Metrics:    adjMetrics,
	})
	lead, err := queryprocessor.Start(ctx, queryprocessor.Config{
		Storage:     state,
		Journal:     n.journal,
		Adjudicator: adjudicatorOf{adj},
		Clock:       n.o.Clock,
		Metrics:     qpMetrics,
		Server:      n.server(),
	})
	if err != nil {
		return nil, err
	}
	if n.o.Metrics != nil {
		n.o.Metrics.ObserveSnapshots(lead.Snapshots().OldestAge)
		n.o.Metrics.ObserveCatalog(lead.CatalogVersions, lead.CatalogBytes)
	}
	n.leader = lead
	n.removeExpiredRecords(lead)
	return lead, nil
}

// removeExpiredRecords starts the removal of the expired records of the
// idempotency keys of the leader lead, until Close. When the removal fails,
// the node stops its owner with the error, as the leader cannot keep its
// promise on the records.
func (n *Node) removeExpiredRecords(lead *queryprocessor.Processor) {
	ctx, stop := context.WithCancel(context.Background())
	n.stopRemoval, n.removed = stop, make(chan struct{})
	go func() {
		defer close(n.removed)
		if err := lead.RemoveExpiredRecords(ctx); err != nil {
			// Stop returns the error of the stop. This goroutine has no
			// caller that could get it.
			_ = n.o.Stop(context.WithoutCancel(ctx), err)
		}
	}()
}

// stateViews is the State Machine as the Query Processor asks it for
// snapshots.
type stateViews struct{ *statemachine.Views }

// View returns a view of the last state.
func (s stateViews) View() (queryprocessor.View, error) {
	v, err := s.Views.View()
	if err != nil {
		return nil, err
	}
	return v, nil
}

// adjudicatorOf is the Adjudicator as the Query Processor asks it.
type adjudicatorOf struct{ *adjudicator.Adjudicator }

// Alone begins a run alone.
func (a adjudicatorOf) Alone(ctx context.Context) (queryprocessor.Alone, error) {
	r, err := a.Adjudicator.Alone(ctx)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// Close stops the node. It ends the removal of the expired records of the
// idempotency keys, and waits until the transactions and the queries of the
// leader end, so that none reads the state after the stores close. Then
// it stops passing entries to the State Machine, and closes the Journal and
// then the State Machine. The Journal first writes out and syncs every entry
// that it received, so a committed entry and an entry in a group that waits
// are both on the disk after Close.
//
// With checkpoint, on a disk, Close first lets the State Machine apply every
// committed entry, and makes a checkpoint, so that the Journal drops the
// segments of the WAL whose entries are all in the checkpoint. The next start
// applies only the entries after it. An entry that the Journal commits while
// it writes out is after the checkpoint, and stays in the WAL. A node whose
// owner stops after a failure closes with no checkpoint, because its state
// can be wrong.
//
// Close returns the first failure of the leader, of Run, of the checkpoint,
// or of a close. A checkpoint that could not be made durable has the mark of
// a failed write.
func (n *Node) Close(ctx context.Context, checkpoint bool) error {
	var err error
	if n.leader != nil {
		n.stopRemoval()
		<-n.removed
		if derr := n.leader.Drain(ctx); derr != nil {
			err = fmt.Errorf("wait for the transactions and the queries of the leader: %w", derr)
		}
	}
	n.stopRun()
	rerr := <-n.ran
	<-n.timed
	if !errors.Is(rerr, context.Canceled) {
		err = errors.Join(err, fmt.Errorf("pass the committed entries to the state machine: %w", rerr))
	} else if err == nil && checkpoint && n.durable {
		if err = n.applyCommitted(); err == nil {
			n.applyMu.Lock()
			err = n.checkpoint()
			n.applyMu.Unlock()
		}
	}
	if cerr := n.journal.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("write out and close the journal: %w", cerr))
	}
	if n.commitLog != nil {
		if cerr := n.commitLog.Close(); cerr != nil {
			if halt.Fatal(cerr) {
				cerr = n.o.Stop(context.WithoutCancel(ctx), cerr)
			}
			err = errors.Join(err, fmt.Errorf("close the CommitLog: %w", cerr))
		}
	}
	if cerr := n.machine.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("close the state machine: %w", cerr))
	}
	return err
}

// applier is the State Machine to which Run of the Journal passes the
// committed entries. It passes each call to the Machine of n. When the
// entries that the Machine applied after the last checkpoint of n, or after
// Open, reach the amount of n, it makes a checkpoint.
//
// The Machine is not safe for concurrent use, so Apply holds applyMu, and a
// checkpoint at its time waits for the apply that runs. The checkpoint after
// an amount runs in the goroutine of Run. Run passes no entry while a
// checkpoint runs, so the commits that wait for the apply of their entry wait
// for the checkpoint too. When the checkpoint fails, Apply returns the error,
// and the Journal stops the owner.
type applier struct{ n *Node }

func (a applier) AppliedLSN() logentry.LSN {
	a.n.applyMu.Lock()
	defer a.n.applyMu.Unlock()
	return a.n.machine.AppliedLSN()
}

func (a applier) Apply(lsn logentry.LSN, data []byte) error {
	n := a.n
	n.applyMu.Lock()
	defer n.applyMu.Unlock()
	if err := n.machine.Apply(lsn, data); err != nil {
		return err
	}
	n.setDue()
	if n.unsaved.Add(int64(len(data))) < n.amount {
		return nil
	}
	return n.checkpoint()
}

// setDue sets the time of the next checkpoint to checkpointTime from now,
// unless it is set. applyMu must be held.
func (n *Node) setDue() {
	if !n.due.IsZero() {
		return
	}
	n.due = n.o.Clock.Now().Add(checkpointTime)
	select {
	case n.dueSet <- struct{}{}:
	default:
	}
}

// checkpoint makes a checkpoint of the State Machine, and passes its LSN to
// the Journal. It makes none when the State Machine applied no entry after
// saved, because the Journal then has no entry to drop. Then it sets the time
// of the next checkpoint when the Journal committed entries after the
// checkpoint, and clears it otherwise. applyMu must be held.
func (n *Node) checkpoint() error {
	n.due = time.Time{}
	lsn := n.machine.AppliedLSN()
	if lsn > n.saved {
		if err := n.machine.Checkpoint(); err != nil {
			return fmt.Errorf("make a checkpoint at LSN %d: %w", lsn, err)
		}
		if err := n.journal.Checkpointed(lsn); err != nil {
			return fmt.Errorf("pass the checkpoint at LSN %d to the journal: %w", lsn, err)
		}
		n.saved = lsn
		n.unsaved.Store(0)
	}
	if n.journal.CommittedLSN() > lsn {
		n.setDue()
	}
	return nil
}

// applyCommitted passes the committed entries after the state of the State
// Machine to it, up to the last committed entry. Run must not run.
func (n *Node) applyCommitted() error {
	target := n.journal.CommittedLSN()
	if n.machine.AppliedLSN() >= target {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := n.journal.Run(ctx, &untilApplied{applier: applier{n}, target: target, done: cancel})
	if !errors.Is(err, context.Canceled) || n.machine.AppliedLSN() < target {
		return fmt.Errorf("pass the committed entries up to LSN %d to the state machine before the checkpoint: %w", target, err)
	}
	return nil
}

// untilApplied is the applier of a node, which calls done when the Machine
// has applied the entries up to target.
type untilApplied struct {
	applier
	target logentry.LSN
	done   func()
}

func (u *untilApplied) Apply(lsn logentry.LSN, data []byte) error {
	err := u.applier.Apply(lsn, data)
	if u.AppliedLSN() >= u.target {
		u.done()
	}
	return err
}

// pending returns the uncheckpointed WAL bytes reported by the CommitLog.
func (n *Node) pending() int64 { return n.commitLog.PendingBytes() }

// Machine returns the State Machine of n, so that a check can read its
// state. The caller must not apply entries to it or close it.
func (n *Node) Machine() *statemachine.Machine { return n.machine }

// Journal returns the Journal of n, so that a check can append entries. The
// caller must not close it, or run it.
func (n *Node) Journal() journal.Log { return n.journal }

// storageStats returns the function that reads the numbers of the metrics of
// the storage engine of the KV Store from tables.
func storageStats(tables *kv.EngineStore) func() (metrics.Storage, error) {
	return func() (metrics.Storage, error) {
		st, err := tables.Stats()
		if err != nil {
			return metrics.Storage{}, err
		}
		steps := make([]metrics.StepBytes, len(st.StepBytes))
		for i, b := range st.StepBytes {
			steps[i] = metrics.StepBytes{Kind: kv.StepKindNames[i], Bytes: b}
		}
		return metrics.Storage{
			WriteBufferBytes: st.WriteBufferBytes, WriteBufferRangeDeletions: st.WriteBufferRangeDeletions,
			WriteStall: st.WriteStall, Level0Runs: st.Level0Runs, MergePendingBytes: st.MergePendingBytes,
			ExtraSlices: st.ExtraSlices, ManifestBytes: st.ManifestBytes, StepBytes: steps,
			PinnedMemoryBytes: st.PinnedMemoryBytes, PinnedDiskBytes: st.PinnedDiskBytes,
			CacheBytes: st.CacheBytes, OpenFiles: st.OpenFiles,
			DeletedDataFiles: st.DeletedDataFiles, DeletedDataOldestAge: st.DeletedDataOldestAge,
			ValueGarbageBytes: st.ValueGarbageBytes, DataFiles: st.DataFiles, ValueFiles: st.ValueFiles,
		}, nil
	}
}

// makeDataDir makes the data directory dir and its missing parents, and
// makes each new name durable. It fails when dir names a file that is not a
// directory.
func makeDataDir(fsys vfs.FS, dir string) error {
	info, err := fsys.Stat(dir)
	switch {
	case err == nil && !info.IsDir():
		return fmt.Errorf("the data directory %s (%s) is a file that is not a directory", dir, serverflags.DataDir.Name())
	case err == nil:
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read the data directory %s (%s): %w", dir, serverflags.DataDir.Name(), err)
	}
	parent := filepath.Dir(dir)
	if parent != dir {
		if err := makeDataDir(fsys, parent); err != nil {
			return err
		}
	}
	if err := fsys.Mkdir(dir); err != nil {
		return fmt.Errorf("make the data directory %s (%s): %w", dir, serverflags.DataDir.Name(), err)
	}
	d, err := fsys.OpenDir(parent)
	if err != nil {
		return fmt.Errorf("open the directory %s to sync the new data directory %s: %w", parent, dir, err)
	}
	serr := d.Sync()
	cerr := d.Close()
	if serr != nil {
		return fmt.Errorf("sync the directory %s after it got the data directory %s: %w", parent, dir, serr)
	}
	if cerr != nil {
		return fmt.Errorf("close the directory %s after its sync: %w", parent, cerr)
	}
	return nil
}

// server returns the state of the server of the node, which system.server
// shows. A node in memory keeps no data on a disk, so it measures no free
// space.
func (n *Node) server() sysview.Server {
	s := sysview.Server{InMemory: n.o.InMemory, MemoryLimit: n.o.MemoryLimit}
	if !n.o.InMemory {
		fsys, dir := n.o.FS, n.o.Dir
		s.DiskFree = func() (uint64, error) {
			space, err := fsys.Statfs(dir)
			if err != nil {
				return 0, fmt.Errorf("read the free space of the data directory %s: %w", dir, err)
			}
			return space.Avail, nil
		}
	}
	return s
}
