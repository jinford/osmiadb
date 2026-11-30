package harness

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/jinford/osmiadb/internal/halt"
	"github.com/jinford/osmiadb/internal/logging"
	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/loglayer/wal"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// ChildMain runs one life of a run in child processes, and ends the process,
// when the process is such a child process. Otherwise it returns at once.
//
// The child process writes the log lines of the server to its stdout, and
// stops itself through a halt.Halter, as the server does. It ends with the
// exit code 0 after a life that ended, and with childFailed when it could
// not run the life.
func ChildMain() {
	path, ok := os.LookupEnv(childEnv)
	if !ok {
		return
	}
	if err := runLife(path); err != nil {
		failChild(err)
	}
	os.Exit(0)
}

// failChild ends a child process that could not run its life because of
// err. The parent reads the line on stderr, which is not a log line. When the
// line cannot be written, the exit code still tells the parent.
func failChild(err error) {
	_, _ = fmt.Fprintf(os.Stderr, "harness: %v\n", err)
	os.Exit(childFailed)
}

// runLife runs the life in the file at path. It returns when the life ended,
// or when it could not run the life. A stop ends the process in the Halter.
func runLife(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read the life: %w", err)
	}
	var spec childSpec
	if err := json.Unmarshal(b, &spec, json.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("decode the life: %w", err)
	}
	ctx := context.Background()
	rec := &recorder{}
	h := halt.New(logging.New(os.Stdout, slog.LevelDebug), func(code int) {
		// The history keeps every operation that can reach the WAL before
		// the process ends: an operation records its start before it
		// appends its entry, and no operation starts after the freeze.
		if err := writeLifeHistory(spec, rec.freeze()); err != nil {
			failChild(fmt.Errorf("after the stop: %w", err))
		}
		os.Exit(code)
	})
	disk, err := faultDisk(vfs.OS{}, spec.Disk)
	if err != nil {
		return err
	}
	w, err := wal.Open(disk, spec.Data, wal.Options{})
	if err != nil {
		if halt.Fatal(err) {
			return h.Stop(ctx, err)
		}
		return fmt.Errorf("open the WAL: %w", err)
	}
	l := halt.NewLog(w, h)
	machines := stateMachines{h: h, disk: disk, dir: spec.State}
	var out *lifeRecord
	if spec.Load {
		out, err = loadLife(ctx, spec, l, machines, rec)
	} else {
		out, err = readLife(ctx, l, machines)
	}
	if err != nil {
		if cerr := l.Close(); cerr != nil && !errors.Is(cerr, loglayer.ErrClosed) {
			err = errors.Join(err, fmt.Errorf("close the WAL: %w", cerr))
		}
		return err
	}
	if err := l.Close(); err != nil {
		return fmt.Errorf("close the WAL: %w", err)
	}
	if err := writeLifeHistory(spec, rec.history()); err != nil {
		return err
	}
	b, err = json.Marshal(out, jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("encode the record of the life: %w", err)
	}
	if err := os.WriteFile(spec.Out, b, 0o644); err != nil {
		return fmt.Errorf("write the record of the life: %w", err)
	}
	return nil
}

// writeLifeHistory writes the history h to the file of the history, for a
// life with Load.
func writeLifeHistory(spec childSpec, h []Event) error {
	if !spec.Load {
		return nil
	}
	return writeFile(spec.History, func(w *bufio.Writer) error { return WriteHistory(w, h) })
}

// freeze stops the recording, and returns the events. Each later start and
// end waits until the process ends. A child process calls it just before it
// ends.
func (r *recorder) freeze() []Event {
	r.mu.Lock()
	return append([]Event(nil), r.events...)
}

// stateMachines opens the State Machines of a life: on new layers in memory,
// or on new layers in the directory dir of the disk of the life. Each error
// of a State Machine stops the process through h, as the server stops.
type stateMachines struct {
	h    *halt.Halter
	disk vfs.FS
	// dir is the directory of the layers on the disk, or "" for layers in
	// memory.
	dir string
}

// stop stops the process because of the error err of what.
func (sm stateMachines) stop(ctx context.Context, what string, err error) error {
	return sm.h.Stop(ctx, fmt.Errorf("%s: %w", what, err))
}

// open opens a State Machine with the empty state.
func (sm stateMachines) open(ctx context.Context) (*statemachine.Machine, error) {
	open := newMachine
	if sm.dir != "" {
		open = func() (*statemachine.Machine, error) {
			return statemachine.Open(sm.disk, sm.dir, statemachine.Start{})
		}
	}
	m, err := open()
	if err != nil {
		return nil, sm.stop(ctx, "open the state machine", err)
	}
	return m, nil
}

// finish returns the state of m, and closes m. A Machine on the disk closes
// first, which makes its layers durable. Then the state is the state of a
// Machine that opens the layers again, as a restart does, so that the layers
// are read back from the disk.
func (sm stateMachines) finish(ctx context.Context, m *statemachine.Machine) (State, error) {
	if sm.dir != "" {
		at := statemachine.Start{LSN: m.AppliedLSN(), LeaderTime: m.LeaderTime()}
		if err := m.Close(); err != nil {
			return State{}, sm.stop(ctx, "close the state machine", err)
		}
		var err error
		if m, err = statemachine.Open(sm.disk, sm.dir, at); err != nil {
			return State{}, sm.stop(ctx, fmt.Sprintf("open the state machine again at LSN %d", at.LSN), err)
		}
	}
	state, err := stateOf(m)
	if err != nil {
		return State{}, errors.Join(sm.stop(ctx, "read the state of the state machine", err), m.Close())
	}
	if err := m.Close(); err != nil {
		return State{}, sm.stop(ctx, "close the state machine", err)
	}
	return state, nil
}

// errCut is why the outcome of the entry of a life with TornTail is unknown.
var errCut = errors.New("the harness cuts the write of the entry in the middle, as a crash during the write does")

// loadLife runs the load of the seed on l, and records the history in rec.
// After the load, it waits until every entry that got an LSN is committed,
// and the State Machine of the life applied it. Then it appends the foreign
// entries and the entry of a torn tail.
func loadLife(ctx context.Context, spec childSpec, l loglayer.Log, machines stateMachines, rec *recorder) (_ *lifeRecord, err error) {
	lm, err := machines.open(ctx)
	if err != nil {
		return nil, err
	}
	finished := false
	defer func() {
		if finished {
			return
		}
		if cerr := lm.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the state machine of the life: %w", cerr))
		}
	}()
	live := &liveMachine{m: lm.Machine}
	liveRun := startRun(ctx, l, live)
	ld := newLeader(l, newSeedClock(spec.Seed), rec)
	plan := newLoad(spec.Seed)
	if err := runWorkers(ctx, ld, plan); err != nil {
		if serr := liveRun.stop(); serr != nil {
			err = errors.Join(err, fmt.Errorf("the state machine of the life stopped: %w", serr))
		}
		return nil, err
	}
	var last statemachine.LSN
	for _, ev := range rec.history() {
		last = max(last, ev.LSN)
	}
	if last > 0 {
		if err := l.WaitCommitted(ctx, last); err != nil {
			return nil, errors.Join(err, liveRun.stop())
		}
	}
	if err := live.progress.wait(ctx, last, liveRun.done); err != nil {
		return nil, errors.Join(fmt.Errorf("the state machine of the life did not apply the entries up to LSN %d: %w", last, err), liveRun.stop())
	}
	if err := liveRun.stop(); err != nil {
		return nil, fmt.Errorf("the state machine of the life stopped: %w", err)
	}
	finished = true
	state, err := machines.finish(ctx, lm)
	if err != nil {
		return nil, err
	}
	layers, err := lm.layers()
	if err != nil {
		return nil, fmt.Errorf("read the layers of the state machine of the life: %w", err)
	}
	out := &lifeRecord{Live: &state, Layers: &layers}

	for i, data := range spec.Foreign {
		lsn, err := l.Append(ctx, data)
		if err == nil {
			err = l.WaitCommitted(ctx, lsn)
		}
		if err != nil {
			return nil, fmt.Errorf("append foreign entry %d: %w", i, err)
		}
	}
	if spec.TornTail {
		cut, err := tornTail(ctx, spec.Data, ld, len(plan.workers))
		if err != nil {
			return nil, err
		}
		out.Cut = cut
	}
	return out, nil
}

// tornTail appends one more entry through ld, as worker w, and waits for its
// commit. It returns the place in the middle of the write of the entry: the
// one file of the data directory dir that the entry made longer, at the
// middle of the bytes that the entry added.
func tornTail(ctx context.Context, dir string, ld *leader, w int) (*tailCut, error) {
	before, err := fileSizes(dir)
	if err != nil {
		return nil, err
	}
	effects := []statemachine.Effect{statemachine.TablePut{Key: []byte("torn"), Value: []byte("the entry of the torn tail")}}
	op, lsn, appendErr, err := ld.appendEntry(ctx, w, effects)
	switch {
	case err != nil:
		return nil, err
	case appendErr != nil:
		return nil, fmt.Errorf("append the entry of the torn tail: %w", appendErr)
	}
	if err := ld.log.WaitCommitted(ctx, lsn); err != nil {
		return nil, fmt.Errorf("wait for the commit of the entry of the torn tail: %w", err)
	}
	ld.history.end(op, w, Unknown, lsn, errCut)
	after, err := fileSizes(dir)
	if err != nil {
		return nil, err
	}
	var cuts []tailCut
	for name, size := range after {
		if old := before[name]; size > old {
			cuts = append(cuts, tailCut{Name: name, Size: old + (size-old)/2})
		}
	}
	if len(cuts) != 1 {
		return nil, fmt.Errorf("the entry of the torn tail made %d files of the data directory longer, want 1: %v", len(cuts), cuts)
	}
	return &cuts[0], nil
}

// fileSizes returns the size of each file in the directory dir.
func fileSizes(dir string) (map[string]int64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("list the data directory: %w", err)
	}
	sizes := map[string]int64{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := os.Stat(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("read the size of a file of the data directory: %w", err)
		}
		sizes[e.Name()] = info.Size()
	}
	return sizes, nil
}

// readLife reads back every committed entry of l, and applies the entries to
// a new State Machine, as a server does when it starts. A refused entry stops
// the process, because the Run of l then fails.
func readLife(ctx context.Context, l loglayer.Log, machines stateMachines) (_ *lifeRecord, err error) {
	m, err := machines.open(ctx)
	if err != nil {
		return nil, err
	}
	finished := false
	defer func() {
		if finished {
			return
		}
		if cerr := m.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the state machine of the life: %w", cerr))
		}
	}()
	r := &restart{m: m.Machine}
	run := startRun(ctx, l, r)
	target := l.CommittedLSN()
	werr := r.progress.wait(ctx, target, run.done)
	if err := run.stop(); err != nil {
		return nil, fmt.Errorf("the replay of the data directory stopped: %w", err)
	}
	if werr != nil {
		return nil, fmt.Errorf("read the committed entries up to LSN %d: %w", target, werr)
	}
	finished = true
	state, err := machines.finish(ctx, m)
	if err != nil {
		return nil, err
	}
	layers, err := m.layers()
	if err != nil {
		return nil, fmt.Errorf("read the layers of the replay: %w", err)
	}
	return &lifeRecord{Commits: r.commits, Replay: &Replay{Path: PathEmpty, State: state}, Layers: &layers}, nil
}

// restart is the State Machine of a life that reads back the committed
// entries. It records each entry, and applies it. Unlike a tap, it fails on
// an entry that the Machine refuses.
type restart struct {
	m        *statemachine.Machine
	progress progress
	// The goroutine of Run writes commits. The life reads it after Run
	// returns.
	commits []Commit
}

func (r *restart) AppliedLSN() statemachine.LSN { return r.m.AppliedLSN() }

// Restore fails, because the commit order before a snapshot is not in the
// data directory.
func (r *restart) Restore(s statemachine.Snapshot) error {
	return fmt.Errorf("the log layer passed a snapshot at LSN %d, and the harness reads the commit order from the first entry", s.LSN)
}

func (r *restart) Apply(lsn statemachine.LSN, data []byte) error {
	r.commits = append(r.commits, Commit{LSN: lsn, Data: append([]byte(nil), data...)})
	if err := r.m.Apply(lsn, data); err != nil {
		return err
	}
	r.progress.set(lsn)
	return nil
}
