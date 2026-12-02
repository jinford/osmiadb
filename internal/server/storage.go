package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync/atomic"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/config"
	"github.com/osmiadb/osmia/internal/gen/defs/serverflags"
	"github.com/osmiadb/osmia/internal/halt"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/loglayer/mem"
	"github.com/osmiadb/osmia/internal/loglayer/wal"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/testport"
	"github.com/osmiadb/osmia/internal/vfs"
)

// The directories in the data directory.
const (
	// walDir holds the WAL Log Layer.
	walDir = "wal"
	// stateDir holds the Table / State layer and the Stream layer of the
	// State Machine.
	stateDir = "state"
)

// The amount of entries after which the server makes a checkpoint while it
// runs: the sum of the sizes of the entries that the State Machine applied
// after the last checkpoint that the storage made, or after open.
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

// storage is the Log Layer and the State Machine of the server. A goroutine
// passes the committed entries of the Log Layer to the State Machine from
// openStorage until close. After each checkpointAmount of entries, that
// goroutine also makes a checkpoint, and saves its snapshot in the Log
// Layer.
type storage struct {
	log     loglayer.Log
	machine *statemachine.Machine
	// durable is true when the storage keeps its data on a disk.
	durable bool
	// amount is the amount of entries, in bytes, after which the goroutine
	// makes a checkpoint.
	amount int64
	// stop ends the Run of the Log Layer.
	stop context.CancelFunc
	// ran receives the error with which Run of the Log Layer returned.
	ran chan error
	// failed receives the error of the stop when Run ends before close.
	// The server then stops serving.
	failed chan error

	// Only Run changes the fields below, and close reads them after Run
	// returned.
	//
	// saved is the LSN after which the Log Layer keeps no snapshot: the
	// LSN of the checkpoint of the State Machine at open, of the snapshot
	// of the Log Layer that Run restored, or of the last snapshot that the
	// storage saved in the Log Layer.
	saved logentry.LSN
	// unsaved is the sum of the sizes of the entries that the State Machine
	// applied after the last checkpoint that the storage made, or after
	// open. The metric of the checkpoint reads it at any time.
	unsaved atomic.Int64
}

// sizes are the sizes of a storage. The zero value of a field means the
// size of the build.
type sizes struct {
	// checkpoint is the amount of entries, in bytes, after which the
	// storage makes a checkpoint.
	checkpoint int64
	// segment is the segment size of the WAL.
	segment int64
}

// openStorage opens the storage of the settings c. With --in-memory, the Log
// Layer and the State Machine keep their data in memory. Otherwise, they keep
// it in the data directory on fsys. openStorage makes the data directory when
// it does not exist. The Table / State layer reads the time of clk.
//
// The Log Layer stops the process through h when it could not make a write
// durable, when it could not read committed data correctly, and when the
// State Machine refuses a committed entry. When opening finds such a case,
// openStorage also stops the process through h. Any other failure to open
// returns a *StartupError.
//
// The Table / State layer writes its data to the disk in its own goroutine.
// When that goroutine meets a failure, it stops the process through h. So
// the stop does not wait for the next entry that the Log Layer passes to the
// State Machine.
//
// The State Machine starts at its last checkpoint, and the Log Layer passes
// it the entries after the checkpoint. While the storage runs, it makes a
// checkpoint after each amount of entries, as applier says.
func openStorage(ctx context.Context, fsys vfs.FS, c config.Config, clk clock.Clock, h *halt.Halter) (*storage, error) {
	return openSized(ctx, fsys, c, clk, h, sizes{})
}

// openSized opens the storage of the settings c, as openStorage does, with
// the sizes z.
func openSized(ctx context.Context, fsys vfs.FS, c config.Config, clk clock.Clock, h *halt.Halter, z sizes) (*storage, error) {
	if z.checkpoint <= 0 {
		z.checkpoint = testport.Threshold(checkpointAmount, smallCheckpointAmount)
	}
	// Stop returns the error of the stop. The goroutine of the layer has no
	// caller that could get it.
	opts := statemachine.Options{OnBroken: func(err error) { _ = h.Stop(context.Background(), err) }, Clock: clk}
	if c.InMemory {
		m, err := statemachine.Open(vfs.NewMem(), stateDir, opts)
		if err != nil {
			return nil, openFailed(ctx, h, fmt.Errorf("open the state machine in memory: %w", err))
		}
		return startStorage(halt.NewLog(mem.New(), h), m, false, z.checkpoint), nil
	}
	if err := makeDataDir(fsys, c.DataDir); err != nil {
		return nil, openFailed(ctx, h, err)
	}
	l, err := wal.Open(fsys, filepath.Join(c.DataDir, walDir), wal.Options{SegmentSize: z.segment})
	if err != nil {
		return nil, openFailed(ctx, h, fmt.Errorf("open the data directory %s (%s): %w", c.DataDir, serverflags.DataDir.Name(), err))
	}
	m, err := statemachine.Open(fsys, filepath.Join(c.DataDir, stateDir), opts)
	if err != nil {
		err = fmt.Errorf("open the data directory %s (%s): %w", c.DataDir, serverflags.DataDir.Name(), err)
		if cerr := l.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the WAL: %w", cerr))
		}
		return nil, openFailed(ctx, h, err)
	}
	return startStorage(halt.NewLog(l, h), m, true, z.checkpoint), nil
}

// openFailed stops the process through h when err is a failed write or
// corrupted data, and returns a *StartupError for err otherwise.
func openFailed(ctx context.Context, h *halt.Halter, err error) error {
	if halt.Fatal(err) {
		return h.Stop(ctx, err)
	}
	return &StartupError{err}
}

// startStorage starts to pass the committed entries of l to m, and to make a
// checkpoint after each amount of entries, in bytes. When Run of l ends
// before close, l has stopped the process, and failed receives the error of
// that stop.
func startStorage(l loglayer.Log, m *statemachine.Machine, durable bool, amount int64) *storage {
	ctx, stop := context.WithCancel(context.Background())
	s := &storage{log: l, machine: m, durable: durable, amount: amount, stop: stop, ran: make(chan error, 1), failed: make(chan error, 1), saved: m.AppliedLSN()}
	go func() {
		err := l.Run(ctx, applier{s})
		if ctx.Err() == nil {
			s.failed <- err
		}
		s.ran <- err
	}()
	return s
}

// applier is the State Machine to which Run of the Log Layer passes the
// committed entries. It passes each call to the Machine of s. When the
// entries that the Machine applied after the last checkpoint of s, or after
// open, reach the amount of s, it makes a checkpoint, and saves its snapshot
// in the Log Layer, which then drops the entries up to it.
//
// The checkpoint runs in the goroutine of Run, because the Machine is not
// safe for concurrent use. Run passes no entry while it runs, so the commits
// that wait for the apply of their entry wait for the checkpoint too. When
// the checkpoint fails, Apply returns the error, and the Log Layer stops the
// process.
type applier struct{ s *storage }

func (a applier) AppliedLSN() logentry.LSN { return a.s.machine.AppliedLSN() }

func (a applier) Restore(snap logentry.Snapshot) error {
	if err := a.s.machine.Restore(snap); err != nil {
		return err
	}
	a.s.saved = snap.LSN
	a.s.unsaved.Store(0)
	return nil
}

func (a applier) Apply(lsn logentry.LSN, data []byte) error {
	if err := a.s.machine.Apply(lsn, data); err != nil {
		return err
	}
	unsaved := a.s.unsaved.Add(int64(len(data)))
	// While the Machine applies again the entries that the Table / State
	// layer held at open, its state is not the state at one LSN, so it
	// makes no snapshot. The checkpoint then waits for the end of those
	// entries.
	if unsaved < a.s.amount || a.s.machine.Replaying() {
		return nil
	}
	return a.s.checkpoint()
}

// close stops passing entries to the State Machine, and closes the Log Layer
// and then the State Machine. The Log Layer first writes out and syncs every
// entry that it received, so a committed entry and an entry in a group that
// waits are both on the disk after close.
//
// With checkpoint, on a disk, close first lets the State Machine apply every
// committed entry, and makes a checkpoint. Then it saves the snapshot of the
// checkpoint in the Log Layer, so that the Log Layer drops the segments of
// the WAL whose entries are all in the checkpoint. The next start begins at
// the checkpoint, and applies only the entries after it. An entry that the
// Log Layer commits while it writes out is after the checkpoint, and stays
// in the WAL.
//
// close returns the first failure of Run, of the checkpoint, or of a close.
// A checkpoint that could not be made durable has the mark of a failed
// write.
func (s *storage) close(checkpoint bool) error {
	s.stop()
	var err error
	if rerr := <-s.ran; !errors.Is(rerr, context.Canceled) {
		err = fmt.Errorf("pass the committed entries to the state machine: %w", rerr)
	} else if checkpoint && s.durable {
		if err = s.applyCommitted(); err == nil {
			err = s.checkpoint()
		}
	}
	if cerr := s.log.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("write out and close the log layer: %w", cerr))
	}
	if cerr := s.machine.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("close the state machine: %w", cerr))
	}
	return err
}

// checkpoint makes a checkpoint of the State Machine, and saves its snapshot
// in the Log Layer. It does nothing when the State Machine applied no entry
// after saved, because the Log Layer then has no entry to drop, and the
// Machine makes a checkpoint at its close. Only the goroutine of Run calls
// it, or close after Run returned.
func (s *storage) checkpoint() error {
	if s.machine.AppliedLSN() <= s.saved {
		return nil
	}
	snap, err := s.machine.Snapshot()
	if err != nil {
		return fmt.Errorf("make a checkpoint at LSN %d: %w", s.machine.AppliedLSN(), err)
	}
	if err := s.log.SaveSnapshot(snap); err != nil {
		return fmt.Errorf("save the snapshot of the checkpoint at LSN %d in the log layer: %w", snap.LSN, err)
	}
	s.saved = snap.LSN
	s.unsaved.Store(0)
	return nil
}

// applyCommitted passes the committed entries after the state of the State
// Machine to it, up to the last committed entry. Run must not run.
func (s *storage) applyCommitted() error {
	target := s.log.CommittedLSN()
	if s.machine.AppliedLSN() >= target {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := s.log.Run(ctx, &untilApplied{applier: applier{s}, target: target, done: cancel})
	if !errors.Is(err, context.Canceled) || s.machine.AppliedLSN() < target {
		return fmt.Errorf("pass the committed entries up to LSN %d to the state machine before the checkpoint: %w", target, err)
	}
	return nil
}

// untilApplied is the applier of a storage, which calls done when the
// Machine has applied the entries up to target.
type untilApplied struct {
	applier
	target logentry.LSN
	done   func()
}

func (u *untilApplied) Restore(snap logentry.Snapshot) error {
	err := u.applier.Restore(snap)
	u.check()
	return err
}

func (u *untilApplied) Apply(lsn logentry.LSN, data []byte) error {
	err := u.applier.Apply(lsn, data)
	u.check()
	return err
}

func (u *untilApplied) check() {
	if u.AppliedLSN() >= u.target {
		u.done()
	}
}

// pending returns the sum of the sizes of the entries that the State Machine
// applied after the last checkpoint that s made, or after open.
func (s *storage) pending() int64 { return s.unsaved.Load() }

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
