package harness

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/osmiadb/osmia/internal/environment/vfs"
)

// keepDisk is the disk of a server process. It passes each call to FS, but
// before it removes a segment of the WAL in the directory wal, it keeps the
// segment with keep. The WAL removes the segments whose entries are all in
// the snapshot of a checkpoint, and the harness reads the commit order from
// the first entry on, so it reads the kept segments too.
//
// keep does not go through FS. So a fault of FS does not fail it, and a disk
// that records each write does not record it: a crash of that disk does not
// lose the commit order.
type keepDisk struct {
	vfs.FS
	wal  string
	keep func(name string) error
}

func (d keepDisk) Remove(name string) error {
	if filepath.Dir(name) == filepath.Clean(d.wal) && strings.HasSuffix(name, walSuffix) {
		if err := d.keep(name); err != nil {
			return fmt.Errorf("keep the WAL segment %s before its removal: %w", name, err)
		}
	}
	return d.FS.Remove(name)
}

// linkInto returns the keep of a keepDisk on the disk of the operating
// system: a second name of the segment in the directory dir. A segment that
// has that second name already is kept: a process that a kill ended after
// the keep and before the removal left it, and the start after it removes
// the segment again.
func linkInto(dir string) func(name string) error {
	return func(name string) error {
		kept := filepath.Join(dir, filepath.Base(name))
		err := os.Link(name, kept)
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		a, aerr := os.Stat(name)
		b, berr := os.Stat(kept)
		if err := errors.Join(aerr, berr); err != nil {
			return err
		}
		if !os.SameFile(a, b) {
			return fmt.Errorf("the directory %s has another file with the name of the segment", dir)
		}
		return nil
	}
}

// copyInto returns the keep of a keepDisk on the disk from: a copy of the
// segment, in the directory dir on the disk of the operating system.
func copyInto(from vfs.FS, dir string) func(name string) error {
	return func(name string) error {
		data, err := vfs.ReadFile(from, name)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, filepath.Base(name)), data, 0o644)
	}
}

// walSuffix ends the name of each segment of the WAL.
const walSuffix = ".wal"
