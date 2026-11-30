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
	// ran receives the error with which Run of the Log Layer returned.
	ran chan error
	// failed receives the error of the stop when Run ends before close.
	// The server then stops serving.
	failed chan error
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
// The server keeps no checkpoint of the State Machine. So the State Machine
// starts at the empty state, and the Log Layer passes it every entry that it
// keeps.
func openStorage(ctx context.Context, c config.Config, h *halt.Halter) (*storage, error) {
	if c.InMemory {
		m, err := statemachine.Open(vfs.NewMem(), stateDir, statemachine.Start{})
		if err != nil {
			return nil, openFailed(ctx, h, fmt.Errorf("open the state machine in memory: %w", err))
		}
		return startStorage(halt.NewLog(mem.New(), h), m), nil
	}
	fsys := vfs.OS{}
	if err := makeDataDir(fsys, c.DataDir); err != nil {
		return nil, openFailed(ctx, h, err)
	}
	l, err := wal.Open(fsys, filepath.Join(c.DataDir, walDir), wal.Options{})
	if err != nil {
		return nil, openFailed(ctx, h, fmt.Errorf("open the data directory %s (%s): %w", c.DataDir, serverflags.DataDir.Name(), err))
	}
	m, err := statemachine.Open(fsys, filepath.Join(c.DataDir, stateDir), statemachine.Start{})
	if err != nil {
		err = fmt.Errorf("open the data directory %s (%s): %w", c.DataDir, serverflags.DataDir.Name(), err)
		if cerr := l.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the WAL: %w", cerr))
		}
		return nil, openFailed(ctx, h, err)
	}
	return startStorage(halt.NewLog(l, h), m), nil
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
func startStorage(l loglayer.Log, m *statemachine.Machine) *storage {
	s := &storage{log: l, machine: m, ran: make(chan error, 1), failed: make(chan error, 1)}
	go func() {
		err := l.Run(context.Background(), m)
		if !errors.Is(err, loglayer.ErrClosed) {
			s.failed <- err
		}
		s.ran <- err
	}()
	return s
}

// close closes the Log Layer, and then the State Machine. The Log Layer
// first writes out and syncs every entry that it received, so a committed
// entry and an entry in a group that waits are both on the disk after close.
// It returns the first failure of Run, or of a close.
func (s *storage) close() error {
	err := s.log.Close()
	if err != nil {
		err = fmt.Errorf("write out and close the log layer: %w", err)
	}
	if rerr := <-s.ran; !errors.Is(rerr, loglayer.ErrClosed) {
		err = errors.Join(fmt.Errorf("pass the committed entries to the state machine: %w", rerr), err)
	}
	if cerr := s.machine.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("close the state machine: %w", cerr))
	}
	return err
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
