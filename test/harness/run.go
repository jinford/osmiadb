package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/loglayer/logtest"
	"github.com/osmiadb/osmia/internal/loglayer/mem"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/vfs"
)

// LogLayer is a Log Layer that the harness runs on.
type LogLayer struct {
	Name string
	// Open opens a new Log Layer with no entries, which keeps its data in the
	// directory dir of disk. A Log Layer that keeps nothing on a disk
	// ignores disk and dir.
	Open func(disk vfs.FS, dir string) (loglayer.Log, error)
	// Reopen closes l, and opens the Log Layer again on what l stored in dir
	// of disk. It is nil for a Log Layer that keeps nothing across a
	// restart. Then the harness reads the committed entries from l itself.
	Reopen func(l loglayer.Log, disk vfs.FS, dir string) (loglayer.Log, error)
}

// Mem is the Log Layer for --in-memory.
var Mem = LogLayer{
	Name: "mem",
	Open: func(vfs.FS, string) (loglayer.Log, error) { return mem.New(), nil },
}

// Faults injects faults into a run. The run calls it at each point where a
// fault can happen. NoFaults injects none.
type Faults interface {
	// Disk returns the disk that the Log Layer of the run reads and writes.
	// disk is the disk that holds the directory of the run.
	Disk(disk vfs.FS) vfs.FS
	// Clock returns the clock that the leader of the run reads. c is the
	// clock that the seed moves.
	Clock(c clock.Clock) clock.Clock
	// BeforeReopen runs after the load, before the run opens the Log Layer
	// again on its data directory dir of disk. It runs only on a Log Layer
	// with Reopen.
	BeforeReopen(disk vfs.FS, dir string) error
	// Stop returns the event that the table of the cases where the DB stops
	// gives for the injected faults. It returns "" when the DB must keep
	// running.
	Stop() string
}

// NoFaults injects no fault.
type NoFaults struct{}

func (NoFaults) Disk(disk vfs.FS) vfs.FS           { return disk }
func (NoFaults) Clock(c clock.Clock) clock.Clock   { return c }
func (NoFaults) BeforeReopen(vfs.FS, string) error { return nil }
func (NoFaults) Stop() string                      { return "" }

// Config is the configuration of a run.
type Config struct {
	Seed     Seed
	LogLayer LogLayer
	// Root is the directory that holds the directories of the runs, on the
	// disk of the operating system. The run makes its own directory in it.
	Root string
	// Faults injects the faults. A nil Faults injects none.
	Faults Faults
}

// Result is the record of a run: what the checkers read, and what they
// found.
type Result struct {
	Seed     Seed
	LogLayer string
	History  []Event
	// Commits are the committed entries in LSN order, as the data directory
	// holds them after the load.
	Commits []Commit
	// Live is the state that the State Machine of the run built while the
	// load ran.
	Live State
	// Layers is the content of the two layers of the State Machine of the
	// run, in the state Live.
	Layers  Model
	Replays []Replay
	Stop    Stop
	// Killed is the number of lives that a kill ended.
	Killed int
	Scenes Scenes
	// Fault describes the fault of a run of the faults.
	Fault string
	// Violations are what the checkers found.
	Violations []Violation
	// Kept is the directory that keeps the run, or "" when the run found no
	// violation and removed its directory.
	Kept string
}

// Run runs the load of cfg.Seed on the Log Layer of cfg, checks the record of
// the run, and returns it. A run that finds a violation keeps its record and
// its data directory in its directory under cfg.Root. Result.Kept names that
// directory.
//
// Run returns an error when it cannot run the load or check it, which is a
// defect in the harness or in its environment and not a violation. Then it
// also keeps the directory of the run, and the error names it.
func Run(ctx context.Context, cfg Config) (*Result, error) {
	if cfg.Faults == nil {
		cfg.Faults = NoFaults{}
	}
	if err := os.MkdirAll(cfg.Root, 0o755); err != nil {
		return nil, fmt.Errorf("make the directory of the runs: %w", err)
	}
	dir, err := os.MkdirTemp(cfg.Root, fmt.Sprintf("%s-seed-%s-", cfg.LogLayer.Name, cfg.Seed))
	if err != nil {
		return nil, fmt.Errorf("make the directory of the run: %w", err)
	}
	res := &Result{Seed: cfg.Seed, LogLayer: cfg.LogLayer.Name}
	if err := run(ctx, cfg, filepath.Join(dir, "data"), res); err != nil {
		res.Kept = dir
		if kerr := res.Keep(dir); kerr != nil {
			err = errors.Join(err, kerr)
		}
		return nil, fmt.Errorf("run the seed %s on the log layer %s, kept in %s: %w", cfg.Seed, cfg.LogLayer.Name, dir, err)
	}
	if len(res.Violations) == 0 {
		if err := os.RemoveAll(dir); err != nil {
			return nil, fmt.Errorf("remove the directory of the run: %w", err)
		}
		return res, nil
	}
	res.Kept = dir
	if err := res.Keep(dir); err != nil {
		return nil, fmt.Errorf("keep the run of the seed %s in %s: %w", cfg.Seed, dir, err)
	}
	return res, nil
}

// run runs the load, reads the data directory, and checks the record.
func run(ctx context.Context, cfg Config, dataDir string, res *Result) (err error) {
	if err := os.Mkdir(dataDir, 0o755); err != nil {
		return fmt.Errorf("make the data directory: %w", err)
	}
	disk := cfg.Faults.Disk(vfs.OS{})
	l, err := cfg.LogLayer.Open(disk, dataDir)
	if err != nil {
		return fmt.Errorf("open the log layer: %w", err)
	}
	// open is the Log Layer that the run has open. A run that fails closes
	// it here.
	open := l
	defer func() {
		if open == nil {
			return
		}
		if cerr := open.Close(); cerr != nil && !errors.Is(cerr, loglayer.ErrClosed) {
			err = errors.Join(err, fmt.Errorf("close the log layer: %w", cerr))
		}
	}()

	lm, err := newMachine()
	if err != nil {
		return fmt.Errorf("open the state machine of the run: %w", err)
	}
	defer func() {
		if cerr := lm.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the state machine of the run: %w", cerr))
		}
	}()
	live := &liveMachine{m: lm.Machine}
	liveRun := logtest.Start(ctx, l, live)
	rec := &recorder{}
	ld := newLeader(l, cfg.Faults.Clock(newSeedClock(cfg.Seed)), rec)
	workersErr := runWorkers(ctx, ld, newLoad(cfg.Seed))
	res.History = rec.history()
	if err := workersErr; err != nil {
		if serr := stopRun(liveRun); serr != nil {
			err = errors.Join(err, fmt.Errorf("the state machine of the run stopped: %w", serr))
		}
		return err
	}

	var stops []error
	// An operation whose worker does not wait for the commit ends while the
	// Log Layer can still commit its entry. So the run waits for the commit
	// of the last entry that Append took before it reads the committed LSN.
	// Otherwise the Log Layer can commit an entry after the State Machine
	// of the run stopped.
	var last logentry.LSN
	for _, ev := range res.History {
		last = max(last, ev.LSN)
	}
	if last > 0 {
		if err := l.WaitCommitted(ctx, last); err != nil {
			stops = append(stops, fmt.Errorf("the log layer did not commit the entry at LSN %d: %w", last, err))
		}
	}
	var lag *Violation
	target := l.CommittedLSN()
	switch err := liveRun.WaitApplied(ctx, target); {
	case errors.Is(err, logtest.ErrStopped):
	case err != nil:
		lag = &Violation{Check: CheckNameHistory, Invariant: "TX-1", Message: fmt.Sprintf("the log layer did not pass the committed entries up to LSN %d to the state machine of the run: %v", target, err)}
	}
	if err := stopRun(liveRun); err != nil {
		stops = append(stops, fmt.Errorf("the state machine of the run stopped: %w", err))
	}
	if res.Live, err = stateOf(live.m); err != nil {
		return fmt.Errorf("read the state of the state machine of the run: %w", err)
	}
	if res.Layers, err = lm.layers(); err != nil {
		return fmt.Errorf("read the layers of the state machine of the run: %w", err)
	}

	if cfg.LogLayer.Reopen != nil {
		if err := cfg.Faults.BeforeReopen(disk, dataDir); err != nil {
			return fmt.Errorf("inject the faults before the restart: %w", err)
		}
		open = nil
		reopened, err := cfg.LogLayer.Reopen(l, disk, dataDir)
		if err != nil {
			stops = append(stops, fmt.Errorf("the log layer did not open again on its data directory: %w", err))
		}
		open = reopened
	}
	if open != nil {
		replayed, err := newMachine()
		if err != nil {
			return fmt.Errorf("open the state machine of the replay: %w", err)
		}
		t, rerr := readBack(ctx, open, replayed.Machine)
		if rerr != nil {
			stops = append(stops, fmt.Errorf("the replay of the data directory stopped: %w", rerr))
		}
		state, err := stateOf(replayed.Machine)
		if cerr := replayed.Close(); cerr != nil {
			err = errors.Join(err, cerr)
		}
		if err != nil {
			return fmt.Errorf("read the state of the replay: %w", err)
		}
		replay := Replay{Path: PathEmpty, State: state}
		if t.refused != nil {
			replay.Error = t.refused.Error()
		}
		res.Commits = t.commits
		res.Replays = []Replay{replay}
		if len(t.commits) > 0 {
			fromSnapshot, err := replayFromSnapshot(ctx, open, t.commits)
			if err != nil {
				return fmt.Errorf("replay from a snapshot: %w", err)
			}
			res.Replays = append(res.Replays, fromSnapshot)
		}
		cerr := open.Close()
		open = nil
		// A Log Layer that stopped by itself can be closed already.
		if cerr != nil && !errors.Is(cerr, loglayer.ErrClosed) {
			return fmt.Errorf("close the log layer: %w", cerr)
		}
	}

	res.Stop = Stop{Want: cfg.Faults.Stop(), Stopped: len(stops) > 0}
	if err := errors.Join(stops...); err != nil {
		res.Stop.Cause = err.Error()
	}
	if err := res.check(lag); err != nil {
		return err
	}
	if sc, ok := cfg.Faults.(sceneCounter); ok {
		res.Scenes.Add(sc.Scenes())
	}
	return nil
}

// sceneCounter is a Faults that counts the scenes of what it injects.
type sceneCounter interface {
	// Scenes returns the scenes of the run, after the run.
	Scenes() Scenes
}

// check runs the checkers on the record, and counts the scenes.
func (res *Result) check(lag *Violation) error {
	if lag != nil {
		res.Violations = append(res.Violations, *lag)
	}
	ops, err := Ops(res.History)
	if err != nil {
		return fmt.Errorf("read the history: %w", err)
	}
	hv, err := CheckHistory(ops, res.Commits, res.Live)
	if err != nil {
		return fmt.Errorf("check the history: %w", err)
	}
	res.Violations = append(res.Violations, hv...)
	res.Violations = append(res.Violations, CheckModel(res.Commits, res.Live, res.Layers)...)
	res.Violations = append(res.Violations, CheckReplay(res.Live, res.Replays)...)
	res.Violations = append(res.Violations, CheckLeaderTime(res.Commits)...)
	res.Violations = append(res.Violations, CheckStop(res.Stop)...)
	res.Scenes = CountScenes(res.History, res.Commits)
	return nil
}

// liveMachine is the State Machine of a run. It passes each call to its
// Machine.
type liveMachine struct {
	m *statemachine.Machine
	// every, when it is not 0, makes the Machine make a checkpoint after
	// each entry whose LSN is a multiple of every.
	every int
	// hold, when it is true, makes the Machine keep a view of the state
	// after each entry whose LSN is a multiple of viewEvery, up to
	// viewsMax views, in views. The life reads them after the load.
	hold  bool
	views []*statemachine.View
}

// The views that a life with the load holds: one after each viewEvery
// entries, and viewsMax at most. Each stays open while the Machine applies
// the later entries, flushes, and merges.
const (
	viewEvery = 5
	viewsMax  = 4
)

func (s *liveMachine) AppliedLSN() logentry.LSN { return s.m.AppliedLSN() }

func (s *liveMachine) Restore(snap logentry.Snapshot) error {
	return s.m.Restore(snap)
}

func (s *liveMachine) Apply(lsn logentry.LSN, data []byte) error {
	if err := s.m.Apply(lsn, data); err != nil {
		return err
	}
	if s.hold && uint64(lsn)%viewEvery == 0 && len(s.views) < viewsMax {
		v, err := s.m.Views().View()
		if err != nil {
			return err
		}
		s.views = append(s.views, v)
	}
	if s.every > 0 && uint64(lsn)%uint64(s.every) == 0 {
		if err := s.m.Checkpoint(); err != nil {
			return err
		}
	}
	return nil
}

// tap is the State Machine that reads the data directory. It records each
// committed entry, and replays it into a new Machine. It accepts every entry,
// also after the Machine refuses one, so that the record has every commit.
type tap struct {
	m *statemachine.Machine
	// restores says that the tap passes a snapshot to its Machine. A tap
	// that records every commit refuses a snapshot.
	restores bool

	// The goroutine of Run writes these fields. The run reads them after Run
	// returns.
	applied logentry.LSN
	commits []Commit
	// refused says why the Machine refused an entry, or is nil.
	refused error
}

func (t *tap) AppliedLSN() logentry.LSN { return t.applied }

// Restore passes the snapshot to the Machine of a tap that restores. Any
// other tap fails, because the commit order before a snapshot is not in the
// data directory.
func (t *tap) Restore(s logentry.Snapshot) error {
	if !t.restores {
		return fmt.Errorf("the log layer passed a snapshot at LSN %d, and the harness reads the commit order from the first entry", s.LSN)
	}
	if t.refused == nil {
		if err := t.m.Restore(s); err != nil {
			t.refused = err
		}
	}
	t.applied = s.LSN
	return nil
}

func (t *tap) Apply(lsn logentry.LSN, data []byte) error {
	t.commits = append(t.commits, Commit{LSN: lsn, Data: append([]byte(nil), data...)})
	if t.refused == nil {
		if err := t.m.Apply(lsn, data); err != nil {
			t.refused = err
		}
	}
	t.applied = lsn
	return nil
}

// readBack reads every committed entry of l, and replays the entries into
// m, which has the empty state. The tap that it returns holds the commits,
// and why m refused an entry. readBack returns an error when Run stops before
// the last committed entry. Then the tap holds what Run passed.
func readBack(ctx context.Context, l loglayer.Log, m *statemachine.Machine) (*tap, error) {
	t := &tap{m: m}
	return t, runTap(ctx, l, t)
}

// runTap runs l on t until t has every committed entry. It returns an error
// when Run stops before the last committed entry.
func runTap(ctx context.Context, l loglayer.Log, t *tap) error {
	r := logtest.Start(ctx, l, t)
	target := l.CommittedLSN()
	werr := r.WaitApplied(ctx, target)
	if err := stopRun(r); err != nil {
		return err
	}
	if werr != nil {
		return fmt.Errorf("read the committed entries up to LSN %d: %w", target, werr)
	}
	return nil
}

// replayFromSnapshot writes the snapshot at the middle of the commits, which
// a Machine builds from the empty state, and gives it to l, which can then
// drop the entries up to it. A new Machine then reads l, which passes the
// snapshot and the entries after it. It returns an error only when it cannot
// build the snapshot, which is a defect in the harness. The commits are in
// the order in which the Log Layer passed them from the empty state.
func replayFromSnapshot(ctx context.Context, l loglayer.Log, commits []Commit) (_ Replay, err error) {
	replay := Replay{Path: PathSnapshot}
	source, err := newMachine()
	if err != nil {
		return replay, err
	}
	for _, c := range commits[:(len(commits)+1)/2] {
		if err := source.Apply(c.LSN, c.Data); err != nil {
			replay.Error = fmt.Sprintf("the entry at LSN %d does not apply: %v", c.LSN, err)
			return replay, source.Close()
		}
	}
	snap, err := source.Snapshot()
	if cerr := source.Close(); cerr != nil {
		err = errors.Join(err, cerr)
	}
	if err != nil {
		return replay, err
	}
	if err := l.SaveSnapshot(snap); err != nil {
		replay.Error = fmt.Sprintf("the log layer did not save the snapshot at LSN %d: %v", snap.LSN, err)
		return replay, nil
	}
	m, err := newMachine()
	if err != nil {
		return replay, err
	}
	defer func() {
		if cerr := m.Close(); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}()
	t := &tap{m: m.Machine, restores: true}
	rerr := runTap(ctx, l, t)
	if replay.State, err = stateOf(m.Machine); err != nil {
		return replay, err
	}
	switch {
	case rerr != nil:
		replay.Error = rerr.Error()
	case t.refused != nil:
		replay.Error = t.refused.Error()
	}
	return replay, nil
}

// stopRun stops r. It returns the error of Run, or nil when Run ended because
// its context ended.
func stopRun(r *logtest.Run) error {
	if err := r.Stop(); !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// readViews reads each view that the Machine of the run holds, and closes
// it. It runs after the Run of the Log Layer returned.
func (s *liveMachine) readViews() ([]TableState, error) {
	var out []TableState
	var errs []error
	for _, v := range s.views {
		ts := TableState{LSN: v.LSN(), Tables: map[string]string{}}
		err := v.Scan(nil, nil, func(key, value []byte) error {
			ts.Tables[string(key)] = string(value)
			return nil
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("read the view at LSN %d: %w", v.LSN(), err))
		}
		if cerr := v.Close(); cerr != nil {
			errs = append(errs, fmt.Errorf("close the view at LSN %d: %w", v.LSN(), cerr))
		}
		out = append(out, ts)
	}
	s.views = nil
	return out, errors.Join(errs...)
}
