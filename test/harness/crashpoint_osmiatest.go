//go:build osmiatest

package harness

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/loglayer/wal"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// A crash point run records a scenario on a disk in memory that records each
// write and each sync (vfs.Recording): the WAL, and a State Machine that keeps
// its layers on the disk and makes checkpoints, under a short load of the
// seed. Then it rebuilds the disk that a crash leaves at every boundary of
// the recording, starts the WAL and the State Machine on it, and checks
// TX-1 and TX-2 at the unit of an entry: the history at the boundary, the
// committed entries, the state, and the two layers.

// The directories of a crash scenario, on its disk.
const (
	crashWAL   = "wal"
	crashState = "state"
)

// crashSegmentSize is the segment size of the WAL of a crash scenario. It is
// small, so that the scenario starts new segments.
const crashSegmentSize = 512

// crashLogLayer is the name of the Log Layer of a crash point run.
const crashLogLayer = "wal-recording"

// crashLoad returns the load of a crash scenario: the first operations of the
// first workers of the load of the seed, so that the recording stays short.
func crashLoad(s Seed) load {
	l := newLoad(s)
	l.workers = l.workers[:min(3, len(l.workers))]
	for w, ops := range l.workers {
		l.workers[w] = ops[:min(6, len(ops))]
	}
	return l
}

// scenario is the record of a crash scenario.
type scenario struct {
	disk *vfs.Recording
	// rec holds the history. The mark of each event is the boundary of the
	// recording at which the event happened.
	rec *recorder
}

// recordScenario runs the crash scenario of the seed s on a new recording.
func recordScenario(ctx context.Context, s Seed) (_ *scenario, err error) {
	disk := vfs.NewRecording(vfs.NewMem())
	sc := &scenario{disk: disk, rec: &recorder{mark: func() int { return len(disk.Ops()) }}}
	l, err := wal.Open(disk, crashWAL, wal.Options{SegmentSize: crashSegmentSize})
	if err != nil {
		return nil, fmt.Errorf("open the WAL: %w", err)
	}
	defer func() {
		if cerr := l.Close(); cerr != nil && !errors.Is(cerr, loglayer.ErrClosed) {
			err = errors.Join(err, fmt.Errorf("close the WAL: %w", cerr))
		}
	}()
	m, err := openMachine(disk, crashState)
	if err != nil {
		return nil, fmt.Errorf("open the state machine: %w", err)
	}
	live := &liveMachine{m: m.Machine, every: checkpointEvery(s.Rand(StreamFaults))}
	liveRun := startRun(ctx, l, live)
	ld := newLeader(l, newSeedClock(s), sc.rec)
	werr := runWorkers(ctx, ld, crashLoad(s))
	var last statemachine.LSN
	for _, ev := range sc.rec.history() {
		last = max(last, ev.LSN)
	}
	if werr == nil && last > 0 {
		werr = l.WaitCommitted(ctx, last)
	}
	if werr == nil {
		werr = live.progress.wait(ctx, last, liveRun.done)
	}
	werr = errors.Join(werr, liveRun.stop(), m.Close())
	if werr != nil {
		return nil, werr
	}
	return sc, nil
}

// prefix returns the events whose marks are at most m. They are the first
// events of the history, because the marks do not go down.
func (r *recorder) prefix(m int) []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for n < len(r.marks) && r.marks[n] <= m {
		n++
	}
	return append([]Event(nil), r.events[:n]...)
}

// crashFate is what a crash keeps of the operations that were not durable.
type crashFate struct {
	name  string
	crash func() vfs.Crash
}

// fateAt returns the fate of the crash at the boundary b of the scenario of
// the seed s.
func fateAt(s Seed, b int) crashFate {
	r := rand.New(rand.NewPCG(uint64(s), uint64(b)))
	switch r.IntN(4) {
	case 0:
		return crashFate{"lose what is not durable", func() vfs.Crash { return vfs.LoseUnsynced }}
	case 1:
		return crashFate{"keep what is not durable", func() vfs.Crash { return vfs.KeepUnsynced }}
	case 2:
		return crashFate{"keep each write in half, and lose the names", func() vfs.Crash { return tearHalf }}
	}
	seed := r.Uint64()
	return crashFate{fmt.Sprintf("keep, lose, or tear at random with the seed %d", seed), func() vfs.Crash {
		return randomFate(rand.New(rand.NewPCG(seed, 0)))
	}}
}

// tearHalf keeps the first half of each write that is not durable, and loses
// the other operations.
func tearHalf(_ int, op vfs.Op) vfs.Fate {
	if op.Kind == vfs.OpWrite && len(op.Data) > 1 {
		return vfs.Fate{Keep: true, Torn: len(op.Data) / 2}
	}
	return vfs.Fate{}
}

// randomFate keeps, loses, or tears each operation at random, except that it
// keeps the names in the directory of the Table / State layer in their
// order. Pebble creates a file and then a marker file that names it, and
// syncs the directory once after both. So it relies on a file system that
// does not keep the later name without the earlier one, as a file system
// that journals its names does. The files of the WAL, of the Stream layer,
// and the checkpoint file get no such order.
func randomFate(r *rand.Rand) vfs.Crash {
	// lost holds the directories of the Table / State layer that lost a
	// name.
	lost := map[string]bool{}
	return func(_ int, op vfs.Op) vfs.Fate {
		f := vfs.Fate{Keep: r.IntN(2) == 0}
		switch op.Kind {
		case vfs.OpWrite:
			if f.Keep && len(op.Data) > 1 && r.IntN(2) == 0 {
				f.Torn = 1 + r.IntN(len(op.Data)-1)
			}
		case vfs.OpTruncate, vfs.OpSync, vfs.OpSyncDir:
		case vfs.OpCreate, vfs.OpMkdir, vfs.OpLink, vfs.OpRename, vfs.OpRemove:
			dir := filepath.Dir(op.Path)
			if filepath.Base(dir) != "kv" {
				break
			}
			if lost[dir] {
				f.Keep = false
			}
			if !f.Keep {
				lost[dir] = true
			}
		}
		return f
	}
}

// runCrashPoints records the crash scenario of the seed s, and checks a
// crash at each boundary of its recording, parallel at a time. It returns
// the record of the run, and the number of crash points. A run that finds a
// violation is kept in its directory under root.
func runCrashPoints(ctx context.Context, root string, s Seed, parallel int) (*Result, int, error) {
	sc, err := recordScenario(ctx, s)
	if err != nil {
		return nil, 0, fmt.Errorf("record the crash scenario: %w", err)
	}
	ops := sc.disk.Ops()
	points := len(ops) + 1
	type outcome struct {
		vs     []Violation
		scenes Scenes
		err    error
	}
	outs := make([]outcome, points)
	next := make(chan int)
	var wg sync.WaitGroup
	for range max(1, parallel) {
		wg.Go(func() {
			for b := range next {
				fate := fateAt(s, b)
				vs, scenes, err := checkCrash(ctx, sc, b, fate)
				where := fmt.Sprintf("crash at boundary %d of %d, after %s, with the fate %q", b, len(ops), opBefore(ops, b), fate.name)
				for i := range vs {
					vs[i].Message = where + ": " + vs[i].Message
				}
				if err != nil {
					err = fmt.Errorf("%s: %w", where, err)
				}
				outs[b] = outcome{vs, scenes, err}
			}
		})
	}
	for b := range points {
		next <- b
	}
	close(next)
	wg.Wait()

	res := &Result{Seed: s, LogLayer: crashLogLayer, History: sc.rec.history(), Scenes: Scenes{}}
	for _, o := range outs {
		if o.err != nil {
			return nil, 0, o.err
		}
		res.Violations = append(res.Violations, o.vs...)
		res.Scenes.Add(o.scenes)
	}
	if len(res.Violations) == 0 {
		return res, points, nil
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, 0, fmt.Errorf("make the directory of the runs: %w", err)
	}
	dir, err := os.MkdirTemp(root, fmt.Sprintf("%s-seed-%s-", crashLogLayer, s))
	if err != nil {
		return nil, 0, fmt.Errorf("make the directory of the run: %w", err)
	}
	res.Kept = dir
	if err := res.Keep(dir); err != nil {
		return nil, 0, fmt.Errorf("keep the crash points of the seed %s in %s: %w", s, dir, err)
	}
	return res, points, nil
}

// opBefore describes the operation before the boundary b.
func opBefore(ops []vfs.Op, b int) string {
	if b == 0 {
		return "no operation"
	}
	return ops[b-1].String()
}

// checkCrash rebuilds the disk that a crash at the boundary b of the scenario
// leaves, with the fate f, starts the WAL and the State Machine on it, and
// checks them. It returns the violations and the scenes. It returns an error
// only when it cannot check the crash, which is a defect in the harness.
func checkCrash(ctx context.Context, sc *scenario, b int, f crashFate) (_ []Violation, _ Scenes, err error) {
	crashed, err := sc.disk.Crash(b, f.crash())
	if err != nil {
		return nil, nil, err
	}
	// The start runs on a recording of the disk after the crash, so that
	// the harness sees the cut of a torn tail.
	disk := vfs.NewRecording(crashed)
	stopped := func(format string, args ...any) ([]Violation, Scenes, error) {
		return CheckStop(Stop{Stopped: true, Cause: fmt.Sprintf(format, args...)}), Scenes{}, nil
	}
	l, err := wal.Open(disk, crashWAL, wal.Options{SegmentSize: crashSegmentSize})
	if err != nil {
		return stopped("the WAL did not open after the crash: %v", err)
	}
	defer func() {
		if cerr := l.Close(); cerr != nil && !errors.Is(cerr, loglayer.ErrClosed) {
			err = errors.Join(err, fmt.Errorf("close the WAL: %w", cerr))
		}
	}()
	scenes := Scenes{}
	for _, op := range disk.Ops() {
		if op.Kind == vfs.OpTruncate && strings.HasSuffix(op.Path, ".wal") {
			scenes[SceneTornTailCut]++
		}
	}
	c := &collector{}
	if err := runUntil(ctx, l, c, &c.progress); err != nil {
		return stopped("the WAL did not pass its committed entries after the crash: %v", err)
	}
	m, err := openMachine(disk, crashState)
	if err != nil {
		return stopped("the state machine did not open after the crash: %v", err)
	}
	r := &restart{m: m.Machine}
	rerr := error(nil)
	if m.AppliedLSN() < l.CommittedLSN() {
		rerr = runUntil(ctx, l, r, &r.progress)
	}
	state, serr := stateOf(m.Machine)
	layers, lerr := m.layers()
	if err := errors.Join(serr, lerr, m.Close()); err != nil {
		return stopped("the state machine failed after the crash: %v", err)
	}
	if rerr != nil {
		return stopped("the state machine did not apply the committed entries after the crash: %v", rerr)
	}
	h := sc.rec.prefix(b)
	ops, err := Ops(h)
	if err != nil {
		return nil, nil, fmt.Errorf("read the history: %w", err)
	}
	vs, err := CheckHistory(ops, c.commits, state)
	if err != nil {
		return nil, nil, fmt.Errorf("check the history: %w", err)
	}
	vs = append(vs, CheckModel(c.commits, state, layers)...)
	vs = append(vs, CheckLeaderTime(c.commits)...)
	scenes.Add(CountScenes(h, c.commits))
	return vs, scenes, nil
}

// collector is a State Machine that records each committed entry, and keeps
// no state.
type collector struct {
	progress progress
	// The goroutine of Run writes these fields. The run reads them after Run
	// returns.
	applied statemachine.LSN
	commits []Commit
}

func (c *collector) AppliedLSN() statemachine.LSN { return c.applied }

// Restore fails, because the commit order before a snapshot is not in the
// data directory.
func (c *collector) Restore(s statemachine.Snapshot) error {
	return fmt.Errorf("the log layer passed a snapshot at LSN %d, and the harness reads the commit order from the first entry", s.LSN)
}

func (c *collector) Apply(lsn statemachine.LSN, data []byte) error {
	c.commits = append(c.commits, Commit{LSN: lsn, Data: append([]byte(nil), data...)})
	c.applied = lsn
	c.progress.set(lsn)
	return nil
}

// runUntil runs l on sm until p, the progress of sm, reaches the last
// committed entry of l. It returns an error when Run stops before it.
func runUntil(ctx context.Context, l loglayer.Log, sm loglayer.StateMachine, p *progress) error {
	target := l.CommittedLSN()
	if sm.AppliedLSN() >= target {
		return nil
	}
	r := startRun(ctx, l, sm)
	werr := p.wait(ctx, target, r.done)
	if err := r.stop(); err != nil {
		return err
	}
	if werr != nil {
		return fmt.Errorf("read the committed entries up to LSN %d: %w", target, werr)
	}
	return nil
}
