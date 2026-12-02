//go:build osmiatest

package harness

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv"
)

// diskFaultsBuilt says whether this build can inject the faults of the disk.
const diskFaultsBuilt = true

// faultDisk returns a disk that passes each operation to disk, and makes the
// operations of faults fail. It calls injected, when it is not nil, before
// each operation that it makes fail, and before a kill of a fault with Kill.
// After a failure of an operation that changes a file of the storage engine,
// it calls after, when it is not nil, before each later operation that
// changes such a file: that operation reaches the disk after the first
// failure of the storage engine (SE-10).
func faultDisk(disk vfs.FS, faults []DiskFault, injected func(), after func(what string)) (vfs.FS, error) {
	if len(faults) == 0 {
		return disk, nil
	}
	in := &injector{faults: faults, seen: make([]int, len(faults)), injected: injected, after: after}
	for _, f := range faults {
		c, ok := diskClasses[f.Op]
		if !ok {
			return nil, fmt.Errorf("a fault of the disk has the class %q; the classes are %s, %s, and %s", f.Op, DiskWrite, DiskSync, DiskRead)
		}
		switch f.Step {
		case "", StepFlush, StepMerge:
		default:
			return nil, fmt.Errorf("a fault of the disk waits for the step %q; the steps are %s and %s", f.Step, StepFlush, StepMerge)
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
	after    func(what string)

	mu sync.Mutex
	// seen holds the number of operations that each fault has seen.
	seen []int
	// failed says that an operation that changes a file of the storage
	// engine failed.
	failed bool
}

func (in *injector) inject(class vfs.Class, path string) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	changes := class != vfs.ClassRead && engineFile(path)
	if in.failed && changes && in.after != nil {
		in.after(fmt.Sprintf("the %s of %s", class, path))
	}
	for i, f := range in.faults {
		if class != in.classes[i] || !strings.Contains(filepath.Base(path), f.File) {
			continue
		}
		if f.Step != "" && (!engineFile(path) || !stepIs(f.Step, stepNow())) {
			continue
		}
		if f.Served && !served.Load() {
			continue
		}
		in.seen[i]++
		if in.seen[i] == f.After+1 {
			if in.injected != nil {
				in.injected()
			}
			if f.Kill {
				killSelf()
			}
			if changes {
				in.failed = true
			}
			return f.Errno
		}
	}
	return nil
}

// runningStep holds the kind of the step of the storage engine that runs in
// this process, as kv.StepKindNames names it, or "" between the steps.
var runningStep atomic.Pointer[string]

// watchSteps makes the storage engine of this process tell runningStep the
// kind of each step that runs. When hold is not nil, each step waits until
// hold is closed before it runs.
func watchSteps(hold <-chan struct{}) {
	kv.SetStepHook(func(kind string) {
		if hold != nil && kind != "" {
			<-hold
		}
		runningStep.Store(&kind)
	})
}

// stepNow returns the kind of the step of the storage engine that runs now,
// or "".
func stepNow() string {
	if k := runningStep.Load(); k != nil {
		return *k
	}
	return ""
}

// stepIs reports whether the step of the kind kind, as kv.StepKindNames
// names it, is a step of the kind want of a DiskFault.
func stepIs(want, kind string) bool {
	switch want {
	case StepFlush:
		return kind == "flush"
	case StepMerge:
		return kind == "level0_merge" || kind == "push_down"
	}
	return false
}

// engineFile reports whether path is in the directory of the storage engine.
func engineFile(path string) bool {
	sep := string(filepath.Separator)
	return strings.Contains(path, sep+engineDir+sep)
}
