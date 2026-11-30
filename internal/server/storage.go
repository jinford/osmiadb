package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/jinford/osmiadb/internal/config"
	"github.com/jinford/osmiadb/internal/gen/defs/serverflags"
	"github.com/jinford/osmiadb/internal/halt"
	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/loglayer/mem"
	"github.com/jinford/osmiadb/internal/loglayer/wal"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// The directories in the data directory.
const (
	// walDir holds the WAL Log Layer.
	walDir = "wal"
	// stateDir holds the Table / State layer and the Stream layer of the
	// State Machine.
	stateDir = "state"
)

// storage is the Log Layer and the State Machine of the server. A goroutine
// passes the committed entries of the Log Layer to the State Machine from
// openStorage until close.
type storage struct {
	log     loglayer.Log
	machine *statemachine.Machine
	// durable is true when the storage keeps its data on a disk.
	durable bool
	// stop ends the Run of the Log Layer.
	stop context.CancelFunc
	// ran receives the error with which Run of the Log Layer returned.
	ran chan error
	// failed receives the error of the stop when Run ends before close.
	// The server then stops serving.
	failed chan error
	// start is the LSN of the first state of the State Machine: the LSN of
	// its checkpoint at open, or of the snapshot of the Log Layer that Run
	// restored. The Log Layer keeps no snapshot after it. Only Run changes
	// it, and close reads it after Run returned.
	start statemachine.LSN
}

// openStorage opens the storage of the settings c. With --in-memory, the Log
// Layer and the State Machine keep their data in memory. Otherwise, they keep
// it in the data directory, on the disk of the operating system. openStorage
// makes the data directory when it does not exist.
//
// The Log Layer stops the process through h when it could not make a write
// durable, when it could not read committed data correctly, and when the
// State Machine refuses a committed entry. When opening finds such a case,
// openStorage also stops the process through h. Any other failure to open
// returns a *StartupError.
//
// The Table / State layer writes its data to the disk in its own goroutines.
// When one of them meets a failure, that goroutine stops the process through
// h. So the stop does not wait for the next entry that the Log Layer passes
// to the State Machine, or for an Apply that waits in the layer and does not
// return.
//
// The State Machine starts at its last checkpoint, and the Log Layer passes
// it the entries after the checkpoint.
//
// Without --in-memory, the storage keeps its data on fsys.
func openStorage(ctx context.Context, fsys vfs.FS, c config.Config, h *halt.Halter) (*storage, error) {
	// Stop returns the error of the stop. The goroutine of the layer has no
	// caller that could get it.
	opts := statemachine.Options{OnBroken: func(err error) { _ = h.Stop(context.Background(), err) }}
	if c.InMemory {
		m, err := statemachine.Open(vfs.NewMem(), stateDir, opts)
		if err != nil {
			return nil, openFailed(ctx, h, fmt.Errorf("open the state machine in memory: %w", err))
		}
		return startStorage(halt.NewLog(mem.New(), h), m, false), nil
	}
	if err := makeDataDir(fsys, c.DataDir); err != nil {
		return nil, openFailed(ctx, h, err)
	}
	l, err := wal.Open(fsys, filepath.Join(c.DataDir, walDir), wal.Options{})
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
	return startStorage(halt.NewLog(l, h), m, true), nil
}

// openFailed stops the process through h when err is a failed write or
// corrupted data, and returns a *StartupError for err otherwise.
func openFailed(ctx context.Context, h *halt.Halter, err error) error {
	if halt.Fatal(err) {
		return h.Stop(ctx, err)
	}
	return &StartupError{err}
}

// startStorage starts to pass the committed entries of l to m. When Run of l
// ends before close, l has stopped the process, and failed receives the
// error of that stop.
func startStorage(l loglayer.Log, m *statemachine.Machine, durable bool) *storage {
	ctx, stop := context.WithCancel(context.Background())
	s := &storage{log: l, machine: m, durable: durable, stop: stop, ran: make(chan error, 1), failed: make(chan error, 1), start: m.AppliedLSN()}
	go func() {
		err := l.Run(ctx, &startTracker{Machine: m, start: &s.start})
		if ctx.Err() == nil {
			s.failed <- err
		}
		s.ran <- err
	}()
	return s
}

// startTracker is a State Machine that passes each call to a Machine, and
// sets start to the LSN of each snapshot that it restores.
type startTracker struct {
	*statemachine.Machine
	start *statemachine.LSN
}

func (t *startTracker) Restore(snap statemachine.Snapshot) error {
	if err := t.Machine.Restore(snap); err != nil {
		return err
	}
	*t.start = snap.LSN
	return nil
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
		err = s.checkpoint()
	}
	if cerr := s.log.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("write out and close the log layer: %w", cerr))
	}
	if cerr := s.machine.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("close the state machine: %w", cerr))
	}
	return err
}

// checkpoint lets the State Machine apply every committed entry, makes a
// checkpoint, and saves its snapshot in the Log Layer. Run must not run.
func (s *storage) checkpoint() error {
	if err := s.applyCommitted(); err != nil {
		return err
	}
	snap, err := s.machine.Snapshot()
	if err != nil {
		return fmt.Errorf("make the checkpoint at the stop: %w", err)
	}
	// The Log Layer refuses a snapshot that is not after the snapshot that
	// it keeps. Then the WAL has no new entry to drop.
	if snap.LSN <= s.start {
		return nil
	}
	if err := s.log.SaveSnapshot(snap); err != nil {
		return fmt.Errorf("save the snapshot of the checkpoint at LSN %d in the log layer: %w", snap.LSN, err)
	}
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
	err := s.log.Run(ctx, &untilApplied{startTracker: startTracker{Machine: s.machine, start: &s.start}, target: target, done: cancel})
	if !errors.Is(err, context.Canceled) || s.machine.AppliedLSN() < target {
		return fmt.Errorf("pass the committed entries up to LSN %d to the state machine before the checkpoint: %w", target, err)
	}
	return nil
}

// untilApplied is a State Machine that passes each call to a Machine, and
// calls done when the Machine has applied the entries up to target.
type untilApplied struct {
	startTracker
	target statemachine.LSN
	done   func()
}

func (u *untilApplied) Restore(snap statemachine.Snapshot) error {
	err := u.startTracker.Restore(snap)
	u.check()
	return err
}

func (u *untilApplied) Apply(lsn statemachine.LSN, data []byte) error {
	err := u.Machine.Apply(lsn, data)
	u.check()
	return err
}

func (u *untilApplied) check() {
	if u.AppliedLSN() >= u.target {
		u.done()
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
