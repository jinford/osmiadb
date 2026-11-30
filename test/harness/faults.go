package harness

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"runtime"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/jinford/osmiadb/internal/clock"
	"github.com/jinford/osmiadb/internal/gen/defs/events"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/testport"
)

// The faults that a run of the faults injects.
const (
	// FaultKill ends the child process of the load with SIGKILL, and starts
	// the DB again on its data directory.
	FaultKill = "kill"
	// FaultCrashPoint stops a fixed scenario at a boundary of a write or a
	// sync of its disk, and recovers from the disk that the crash leaves.
	FaultCrashPoint = "crash_point"
	// FaultWrite makes a sync fail, or a write fail with an I/O error.
	FaultWrite = "write_failure"
	// FaultCorruption changes a bit of a committed WAL frame, or makes a
	// read fail with an I/O error.
	FaultCorruption = "corruption"
	// FaultClock makes the clock under the leader clock jump forward and
	// back.
	FaultClock = "clock_jump"
)

// FaultNames are the names of the faults.
var FaultNames = []string{FaultKill, FaultCrashPoint, FaultWrite, FaultCorruption, FaultClock}

// Size is the size of a run of the faults: the number of times that it
// injects each fault. Each run of a fault injects the fault once, except a
// crash point run, which stops its scenario at every boundary of its
// recording.
type Size struct {
	Kills int
	// CrashPoints is the least number of crash points. The run of the faults
	// runs scenarios until the boundaries of their recordings reach it.
	CrashPoints   int
	WriteFailures int
	Corruptions   int
	ClockJumps    int
	// Parallel is the number of runs at a time. 0 means the number of the
	// CPUs that the process can use.
	Parallel int
}

// The variants of each fault. Run i of a fault runs variant i modulo the
// number of its variants, so that a run with as many runs as variants runs
// each variant once.
const (
	// killVariants: a kill at the sync of a frame, at an event of the
	// history, and at a time.
	killVariants = 3
	// writeVariants: a failed sync, and a write with an I/O error.
	writeVariants = 2
)

// corruptionVariants returns the number of the variants of a corruption: a
// change of a bit of a frame before the last frame, a change of a bit of the
// last frame, and, in the test-only build, a read with an I/O error.
func corruptionVariants() int {
	if diskFaultsBuilt {
		return 3
	}
	return 2
}

// ShortSize returns the size of the faults of the short run: each variant of
// each fault that this build can inject, once.
func ShortSize() Size {
	s := Size{Kills: killVariants, Corruptions: corruptionVariants(), ClockJumps: 1}
	if diskFaultsBuilt {
		s.CrashPoints, s.WriteFailures = 1, writeVariants
	}
	return s
}

// CompletionSize is the size of the faults of the completion run: 10,000
// kills, and 1,000 of each other fault. It needs the test-only build.
var CompletionSize = Size{Kills: 10000, CrashPoints: 1000, WriteFailures: 1000, Corruptions: 1000, ClockJumps: 1000}

// check returns an error when this build cannot run a run of the size.
func (s Size) check() error {
	if s.Kills < 0 || s.CrashPoints < 0 || s.WriteFailures < 0 || s.Corruptions < 0 || s.ClockJumps < 0 || s.Parallel < 0 {
		return fmt.Errorf("the size %+v has a negative number", s)
	}
	if !diskFaultsBuilt && (s.CrashPoints > 0 || s.WriteFailures > 0) {
		return errors.New("the crash points and the write failures need the test-only build; run the tests with -tags osmiatest")
	}
	return nil
}

// Scenes returns the scenes that a run of the faults of the size aims at.
// Each one must happen at least once.
func (s Size) Scenes() []string {
	out := []string{SceneTableAndStream, SceneUnknown}
	if s.Kills > 0 {
		out = append(out, SceneKillInGroupCommit)
	}
	if s.CrashPoints > 0 {
		out = append(out, SceneTornTailCut)
	}
	if s.WriteFailures > 0 {
		out = append(out, SceneStopOnFailedSync)
	}
	if s.WriteFailures > 1 {
		out = append(out, SceneStopOnWriteError)
	}
	if s.Corruptions > 0 {
		out = append(out, SceneStopOnChecksum)
	}
	if s.Corruptions > 2 && diskFaultsBuilt {
		out = append(out, SceneStopOnReadError)
	}
	if s.ClockJumps > 0 {
		out = append(out, SceneClockBack)
	}
	return out
}

// FaultConfig is the configuration of a run of the faults.
type FaultConfig struct {
	// Seed decides the seed of each run, and so its load and its faults.
	Seed Seed
	// Root is the directory that holds the directories of the runs.
	Root string
	Size Size
	// Defects names the defect switches of the test-only build that the
	// runs turn on. RunFaults turns them on in this process while it runs,
	// for the runs in this process, and turns them off before it returns.
	// Each child process turns them on too. Any other code of the DB that
	// runs in this process meanwhile has them on as well.
	Defects []string
}

// checkDefects returns an error when this build cannot turn on the defect
// switches names.
func checkDefects(names []string) error {
	if len(names) > 0 && !testport.Enabled {
		return fmt.Errorf("the defect switches %q need the test-only build; run the tests with -tags osmiatest", names)
	}
	return nil
}

// FaultReport is the record of a run of the faults.
type FaultReport struct {
	Seed Seed
	// Injected holds the number of times that the run injected each fault.
	Injected map[string]int
	// Scenes holds the scenes of all the runs.
	Scenes Scenes
	// Runs is the number of runs.
	Runs int
	// Failed holds the runs that found a violation. Each one is kept in its
	// directory under the root.
	Failed []*Result
}

// faultRun is one run of a fault.
type faultRun struct {
	fault   string
	variant int
	// seed decides the load of the run and the point of its fault.
	seed Seed
}

func (fr faultRun) String() string {
	return fmt.Sprintf("%s variant %d with the seed %s", fr.fault, fr.variant, fr.seed)
}

// faultSeed returns the seed of run i of fault f in a run of the faults with
// the seed s.
func faultSeed(s Seed, f, i int) Seed {
	return Seed(rand.New(rand.NewPCG(uint64(s), StreamFaults<<40|uint64(f)<<32|uint64(i))).Uint64())
}

// RunFaults runs the faults of cfg.Size, each in a run of its own, and
// returns the record of all of them. The seed of each run comes from
// cfg.Seed. A run that finds a violation is kept in its directory under
// cfg.Root, and is in FaultReport.Failed.
//
// RunFaults returns an error when it cannot run a run or check it, which is
// a defect in the harness or in its environment.
func RunFaults(ctx context.Context, cfg FaultConfig) (*FaultReport, error) {
	if err := cfg.Size.check(); err != nil {
		return nil, err
	}
	if err := checkDefects(cfg.Defects); err != nil {
		return nil, err
	}
	for _, name := range cfg.Defects {
		testport.SetDefect(name, true)
	}
	defer func() {
		for _, name := range cfg.Defects {
			testport.SetDefect(name, false)
		}
	}()
	parallel := cfg.Size.Parallel
	if parallel == 0 {
		parallel = runtime.GOMAXPROCS(0)
	}
	rep := &FaultReport{Seed: cfg.Seed, Injected: map[string]int{}, Scenes: Scenes{}}
	for _, name := range FaultNames {
		rep.Injected[name] = 0
	}
	var runs []faultRun
	add := func(f int, n, variants int) {
		for i := range n {
			runs = append(runs, faultRun{fault: FaultNames[f], variant: i % variants, seed: faultSeed(cfg.Seed, f, i)})
		}
	}
	add(0, cfg.Size.Kills, killVariants)
	add(2, cfg.Size.WriteFailures, writeVariants)
	add(3, cfg.Size.Corruptions, corruptionVariants())
	add(4, cfg.Size.ClockJumps, 1)

	var mu sync.Mutex
	collect := func(fr faultRun, res *Result, injected int) {
		mu.Lock()
		defer mu.Unlock()
		rep.Runs++
		rep.Injected[fr.fault] += injected
		rep.Scenes.Add(res.Scenes)
		if len(res.Violations) > 0 {
			rep.Failed = append(rep.Failed, res)
		}
	}
	// The scenarios of the crash points run one after the other. Each one
	// runs its crash points in parallel.
	for i := 0; rep.Injected[FaultCrashPoint] < cfg.Size.CrashPoints; i++ {
		fr := faultRun{fault: FaultCrashPoint, seed: faultSeed(cfg.Seed, 1, i)}
		res, points, err := runCrashPoints(ctx, cfg.Root, fr.seed, parallel)
		if err != nil {
			return nil, fmt.Errorf("run the %s: %w", fr, err)
		}
		res.Fault = fr.String()
		collect(fr, res, points)
	}

	work := make(chan faultRun)
	errs := make([]error, parallel)
	var wg sync.WaitGroup
	for w := range parallel {
		wg.Go(func() {
			for fr := range work {
				if errs[w] != nil || ctx.Err() != nil {
					continue
				}
				res, injected, err := fr.run(ctx, cfg.Root, cfg.Defects)
				if err != nil {
					errs[w] = fmt.Errorf("run the %s: %w", fr, err)
					continue
				}
				res.Fault = fr.String()
				collect(fr, res, injected)
			}
		})
	}
	for _, fr := range runs {
		work <- fr
	}
	close(work)
	wg.Wait()
	if err := errors.Join(append(errs, ctx.Err())...); err != nil {
		return nil, err
	}
	return rep, nil
}

// run runs the run of the fault, and returns its record, and the number of
// times that it injected its fault. Each child process of the run turns on
// the defect switches defects.
func (fr faultRun) run(ctx context.Context, root string, defects []string) (*Result, int, error) {
	if fr.fault == FaultClock {
		faults := newClockFaults(fr.seed)
		res, err := Run(ctx, Config{Seed: fr.seed, LogLayer: Mem, Root: root, Faults: faults})
		if err != nil {
			return nil, 0, err
		}
		return res, min(1, faults.jumped()), nil
	}
	var lives []Life
	switch fr.fault {
	case FaultKill:
		lives = planKill(fr.seed, fr.variant)
	case FaultWrite:
		lives = planWrite(fr.seed, fr.variant)
	case FaultCorruption:
		lives = planCorruption(fr.seed, fr.variant)
	default:
		return nil, 0, fmt.Errorf("the harness has no run of the fault %q", fr.fault)
	}
	res, err := RunProcess(ctx, ProcessConfig{Seed: fr.seed, Root: root, Lives: lives, Defects: defects})
	if err != nil {
		return nil, 0, err
	}
	injected := res.Killed
	for _, name := range []string{SceneStopOnFailedSync, SceneStopOnWriteError, SceneStopOnChecksum, SceneStopOnReadError} {
		injected += int(res.Scenes[name])
	}
	return res, min(1, injected), nil
}

// killWindow is the length of the time from the start of a life in which a
// kill at a time lands.
const killWindow = 30 * time.Millisecond

// planKill returns the lives of a run of a kill: a life with the load, which
// the harness kills, and a restart, which starts the State Machine at the
// checkpoint that the killed life left. Variant 0 kills at the sync of a WAL
// frame, variant 1 at an event of the history, and variant 2 at a time.
func planKill(s Seed, variant int) []Life {
	r := s.Rand(StreamFaults)
	plan := newLoad(s)
	k := &Kill{}
	switch variant {
	case 0:
		k.FrameSync = 1 + r.IntN(max(1, plan.minFrames()))
	case 1:
		k.Events = 1 + r.IntN(2*plan.operations())
	default:
		k.After = time.Duration(r.Int64N(int64(killWindow)))
	}
	return []Life{
		{Load: true, StateOnDisk: true, Checkpoint: checkpointEvery(r), Kill: k},
		{StateOnDisk: true, KeepState: true},
	}
}

// checkpointEvery returns the number of entries between the checkpoints of
// the State Machine of a life with the load.
func checkpointEvery(r *rand.Rand) int { return 2 + r.IntN(11) }

// planWrite returns the lives of a run of a write failure: a life with the
// load, in which one write or one sync fails, and which stops, and a restart,
// which starts the State Machine at the checkpoint that the stopped life
// left. Variant 0 makes a sync fail, and variant 1 a write. The failed
// operation is on a WAL segment, on a file of the Table / State layer, or on
// a segment of the Stream layer. It is at a point that the load reaches in
// every run of the seed.
func planWrite(s Seed, variant int) []Life {
	r := s.Rand(StreamFaults)
	every := checkpointEvery(r)
	plan := newLoad(s)
	frames, appends := plan.minFrames(), plan.minStreamAppends()
	f := DiskFault{Op: DiskSync, Errno: syscall.EIO}
	if variant == 1 {
		f.Op = DiskWrite
	}
	switch target := r.IntN(4); {
	case target == 2:
		// The first flush of the Table / State layer creates a file and
		// writes to it, and syncs it.
		f.File = ".sst"
		if f.Op == DiskWrite {
			f.After = r.IntN(2)
		}
	case target == 3 && appends > 0:
		// The Stream layer creates a segment, and writes each append to
		// it. A checkpoint syncs it.
		f.File = ".seg"
		if f.Op == DiskWrite {
			f.After = r.IntN(appends)
		}
	default:
		// The WAL creates its first segment, writes its header, syncs it,
		// and renames it. Then it writes each frame and syncs it.
		f.File = ".wal"
		if f.Op == DiskWrite {
			f.After = r.IntN(3 + frames)
		} else {
			f.After = r.IntN(1 + frames)
		}
	}
	return []Life{
		{Load: true, StateOnDisk: true, Checkpoint: every, Disk: []DiskFault{f}, Want: events.WriteFailed("").Event()},
		{StateOnDisk: true, KeepState: true},
	}
}

// planCorruption returns the lives of a run of a corruption. Variant 0
// changes a bit of a WAL frame before the last frame, and variant 1 of the
// last frame. The DB then stops at each start: it does not skip the frame.
// Variant 2 makes one read fail with an I/O error: of a WAL segment while
// the load runs, of a WAL segment when the DB starts, or of a file of a
// layer of the State Machine when the life opens it again. The read error
// does not stay, so the start after the stop reads the data.
func planCorruption(s Seed, variant int) []Life {
	r := s.Rand(StreamFaults)
	every := checkpointEvery(r)
	corrupted := events.DataCorrupted("").Event()
	if variant < 2 {
		return []Life{
			{Load: true, StateOnDisk: true, Checkpoint: every},
			{StateOnDisk: true, KeepState: true},
			{StateOnDisk: true, KeepState: true, Flip: &Flip{Last: variant == 1, Seed: r.Uint64()}, Want: corrupted},
			{StateOnDisk: true, KeepState: true, Want: corrupted},
		}
	}
	frames := newLoad(s).minFrames()
	load := Life{Load: true, StateOnDisk: true, Checkpoint: every}
	switch target := r.IntN(3); {
	case target == 0 && frames > 0:
		// The State Machine of the life reads each committed frame: its
		// header, and then the frame.
		load.Disk = []DiskFault{{Op: DiskRead, File: ".wal", After: r.IntN(2 * frames), Errno: syscall.EIO}}
		load.Want = corrupted
	case target == 2:
		// The life opens the State Machine again at its end, and reads the
		// files of its layers.
		file := ".sst"
		if r.IntN(2) == 1 {
			file = ".seg"
		}
		load.Disk = []DiskFault{{Op: DiskRead, File: file, Errno: syscall.EIO}}
		load.Want = corrupted
	default:
		// The start reads the whole segment, and then the replay reads
		// each frame.
		return []Life{
			load,
			{StateOnDisk: true, KeepState: true, Disk: []DiskFault{{Op: DiskRead, File: ".wal", After: r.IntN(1 + 2*frames), Errno: syscall.EIO}}, Want: corrupted},
			{StateOnDisk: true, KeepState: true},
		}
	}
	return []Life{load, {StateOnDisk: true, KeepState: true}}
}

// minFrames returns a number of WAL frames that the load writes in every run:
// the most operations of one worker that wait for their commits. A worker
// appends its next entry only after the commit of an entry that it waits
// for, so the entries of these operations are in different frames.
func (l load) minFrames() int {
	n := 0
	for _, ops := range l.workers {
		waits := 0
		for _, op := range ops {
			if !op.cancel && !op.noWait {
				waits++
			}
		}
		n = max(n, waits)
	}
	return n
}

// minStreamAppends returns a number of writes to the segments of the Stream
// layer that the State Machine makes in every run of the load: the entries
// with a StreamAppend of the operations that the worker does not cancel.
func (l load) minStreamAppends() int {
	n := 0
	for _, ops := range l.workers {
		for _, op := range ops {
			if op.cancel {
				continue
			}
			for _, eff := range op.effects {
				if _, ok := eff.(statemachine.StreamAppend); ok {
					n++
					break
				}
			}
		}
	}
	return n
}

// operations returns the number of the operations of the load. The leader
// reads its clock once for each operation, and the history has a start and
// an end of each operation.
func (l load) operations() int {
	n := 0
	for _, ops := range l.workers {
		n += len(ops)
	}
	return n
}

// clockJump is a jump of the clock under the leader clock: from the reading
// with the number At on, the clock is By later than before.
type clockJump struct {
	At int
	By time.Duration
}

// clockPlan returns the jumps of the clock of a run of the load plan with
// the seed s: 2 to 6 jumps, at least one forward and one back. A jump back
// is at least one second, so that the reading after it is before the
// reading before it.
func clockPlan(s Seed, plan load) []clockJump {
	r := s.Rand(StreamFaults)
	n := 2 + r.IntN(5)
	readings := max(2, plan.operations())
	jumps := make([]clockJump, n)
	back := r.IntN(2)
	for i := range jumps {
		jumps[i].At = 1 + r.IntN(readings-1)
		forward := i != back && (i < 2 || r.IntN(2) == 0)
		if forward {
			jumps[i].By = time.Duration(1 + r.Int64N(int64(2*time.Hour)))
		} else {
			jumps[i].By = -(time.Second + time.Duration(r.Int64N(int64(48*time.Hour))))
		}
	}
	sort.SliceStable(jumps, func(i, j int) bool { return jumps[i].At < jumps[j].At })
	return jumps
}

// jumpClock is the clock of the operating system, as the server sees it, when
// it jumps forward and back. Its time is the time of the clock under it, plus
// the jumps that it made.
type jumpClock struct {
	base clock.Clock

	mu sync.Mutex
	// jumps are the jumps that the clock did not make yet, in order.
	jumps  []clockJump
	reads  int
	offset time.Duration
	last   time.Time
	// jumped is the number of jumps that the clock made, and back is the
	// number of readings that are before the reading before them.
	jumped int
	back   int
}

var _ clock.Clock = (*jumpClock)(nil)

func (c *jumpClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.jumps) > 0 && c.jumps[0].At <= c.reads {
		c.offset += c.jumps[0].By
		c.jumps = c.jumps[1:]
		c.jumped++
	}
	t := c.base.Now().Add(c.offset)
	if c.reads > 0 && t.Before(c.last) {
		c.back++
	}
	c.reads++
	c.last = t
	return t
}

// clockFaults makes the clock under the leader clock of a run jump forward
// and back.
type clockFaults struct {
	NoFaults
	jumps []clockJump
	clock *jumpClock
}

func newClockFaults(s Seed) *clockFaults {
	return &clockFaults{jumps: clockPlan(s, newLoad(s))}
}

func (f *clockFaults) Clock(c clock.Clock) clock.Clock {
	f.clock = &jumpClock{base: c, jumps: append([]clockJump(nil), f.jumps...)}
	return f.clock
}

// jumped returns the number of jumps that the clock of the run made.
func (f *clockFaults) jumped() int {
	if f.clock == nil {
		return 0
	}
	f.clock.mu.Lock()
	defer f.clock.mu.Unlock()
	return f.clock.jumped
}

// Scenes returns the scenes of the clock of the run.
func (f *clockFaults) Scenes() Scenes {
	if f.clock == nil {
		return Scenes{SceneClockBack: 0}
	}
	f.clock.mu.Lock()
	defer f.clock.mu.Unlock()
	return Scenes{SceneClockBack: uint64(f.clock.back)}
}
