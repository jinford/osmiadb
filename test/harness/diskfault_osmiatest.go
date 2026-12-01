//go:build osmiatest

package harness

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/osmiadb/osmia/internal/vfs"
)

// diskFaultsBuilt says whether this build can inject the faults of the disk.
const diskFaultsBuilt = true

// faultDisk returns a disk that passes each operation to disk, and makes the
// operations of faults fail. It calls injected, when it is not nil, before
// each operation that it makes fail.
func faultDisk(disk vfs.FS, faults []DiskFault, injected func()) (vfs.FS, error) {
	if len(faults) == 0 {
		return disk, nil
	}
	in := &injector{faults: faults, seen: make([]int, len(faults)), injected: injected}
	for _, f := range faults {
		c, ok := diskClasses[f.Op]
		if !ok {
			return nil, fmt.Errorf("a fault of the disk has the class %q; the classes are %s, %s, and %s", f.Op, DiskWrite, DiskSync, DiskRead)
		}
		in.classes = append(in.classes, c)
	}
	return vfs.NewFault(disk, in.inject), nil
}

// diskClasses holds the class of vfs.Fault of each class of a DiskFault.
var diskClasses = map[string]vfs.Class{
	DiskWrite: vfs.ClassWrite,
	DiskSync:  vfs.ClassSync,
	DiskRead:  vfs.ClassRead,
}

// injector decides which operations of a Fault fail. Its method is safe for
// concurrent use.
type injector struct {
	faults   []DiskFault
	classes  []vfs.Class
	injected func()

	mu sync.Mutex
	// seen holds the number of operations that each fault has seen.
	seen []int
}

func (in *injector) inject(class vfs.Class, path string) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	for i, f := range in.faults {
		if class != in.classes[i] || !strings.Contains(filepath.Base(path), f.File) {
			continue
		}
		in.seen[i]++
		if in.seen[i] == f.After+1 {
			if in.injected != nil {
				in.injected()
			}
			return f.Errno
		}
	}
	return nil
}
