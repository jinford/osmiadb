package harness

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/osmiadb/osmia/internal/vfs"
)

// keepDisk is the disk of a server process. It passes each call to FS, but a
// segment that the WAL in the directory wal removes moves to the directory
// keep first. The WAL removes the segments whose entries are all in the
// snapshot of a checkpoint, and the harness reads the commit order from the
// first entry on, so it reads the segments in keep too.
type keepDisk struct {
	vfs.FS
	wal, keep string
}

func (d keepDisk) Remove(name string) error {
	if filepath.Dir(name) == filepath.Clean(d.wal) && strings.HasSuffix(name, walSuffix) {
		if err := d.FS.Link(name, filepath.Join(d.keep, filepath.Base(name))); err != nil {
			return fmt.Errorf("keep the WAL segment %s before its removal: %w", name, err)
		}
	}
	return d.FS.Remove(name)
}

// walSuffix ends the name of each segment of the WAL.
const walSuffix = ".wal"
