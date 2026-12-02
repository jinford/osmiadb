package manifest

import (
	"errors"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
)

// fixture is what a call of a failure test runs on.
type fixture struct {
	fsys *disk.FS
	b    *breaks
	d    *Dir
	e    *engine
	h    *Hold
}

// opened returns a fixture with the directory "kv" open on ffs, after a step
// with new files, and with a hold of that state when hold is true, after a
// step that drops the data files of the held state.
func opened(t *testing.T, ffs *faultFS, hold bool) *fixture {
	t.Helper()
	fsys, b := newDisk(ffs)
	d, err := Open(fsys, "kv")
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{fsys: fsys, b: b, d: d, e: newEngine(d, 20)}
	f.e.mustStep(t, change{data: 2, values: 1, applied: "a"})
	if hold {
		f.h = mustHold(t, d, f.e.state)
		f.e.mustStep(t, change{data: 1, drop: dataNames(f.e.state)})
	}
	return f
}

// failurePlaces are the calls that a failure test fails at each operation.
var failurePlaces = []struct {
	name    string
	prepare func(t *testing.T) (*faultFS, *fixture)
	call    func(f *fixture) error
}{
	{"the open of a new directory", func(t *testing.T) (*faultFS, *fixture) {
		ffs := newFaultFS(vfs.NewMem())
		fsys, b := newDisk(ffs)
		return ffs, &fixture{fsys: fsys, b: b}
	}, func(f *fixture) (err error) {
		f.d, err = Open(f.fsys, "kv")
		return err
	}},
	{"the open of a directory that a first open left", func(t *testing.T) (*faultFS, *fixture) {
		mem := vfs.NewMem()
		leftByFirstOpen(t, mem)
		ffs := newFaultFS(mem)
		fsys, b := newDisk(ffs)
		return ffs, &fixture{fsys: fsys, b: b}
	}, func(f *fixture) (err error) {
		f.d, err = Open(f.fsys, "kv")
		return err
	}},
	{"the open of a directory with a manifest", func(t *testing.T) (*faultFS, *fixture) {
		ffs := newFaultFS(newFilled(t).mem)
		fsys, b := newDisk(ffs)
		return ffs, &fixture{fsys: fsys, b: b}
	}, func(f *fixture) (err error) {
		f.d, err = Open(f.fsys, "kv")
		return err
	}},
	{"a switch", func(t *testing.T) (*faultFS, *fixture) {
		ffs := newFaultFS(vfs.NewMem())
		return ffs, opened(t, ffs, false)
	}, func(f *fixture) error {
		return f.e.step(change{data: 1, values: 1, drop: dataNames(f.e.state)[:1]})
	}},
	{"a release", func(t *testing.T) (*faultFS, *fixture) {
		ffs := newFaultFS(vfs.NewMem())
		return ffs, opened(t, ffs, true)
	}, func(f *fixture) error { return f.h.Release() }},
	{"a close", func(t *testing.T) (*faultFS, *fixture) {
		ffs := newFaultFS(vfs.NewMem())
		return ffs, opened(t, ffs, true)
	}, func(f *fixture) error { return f.d.Close() }},
}

// markOf returns the mark of the failure of the operation op: corrupted data
// for a read, and a failed write for a change of the disk.
func markOf(op string) error {
	kind, path, _ := strings.Cut(op, " ")
	switch {
	case kind == "open", kind == "read", kind == "list", kind == "stat", kind == "fstat",
		kind == "close" && !strings.HasSuffix(path, TempSuffix):
		return diskerr.ErrDataCorrupted
	}
	return diskerr.ErrWriteFailed
}

// TestAFailureAtEachOperationBreaksTheFS fails each operation of each call
// in turn. The call returns the failure with its mark, the FS breaks once,
// and no later operation changes the disk. A switch calls swap only when the
// failure comes after the sync that makes the new manifest durable.
func TestAFailureAtEachOperationBreaksTheFS(t *testing.T) {
	for _, p := range failurePlaces {
		t.Run(p.name, func(t *testing.T) {
			ffs, f := p.prepare(t)
			start := len(ffs.record())
			if err := p.call(f); err != nil {
				t.Fatal(err)
			}
			clean := ffs.record()[start:]
			// The sync that makes the new manifest of a switch durable is
			// the last sync of the directory.
			durable := -1
			for i, o := range clean {
				if o == "syncdir kv" {
					durable = i
				}
			}
			for i, op := range clean {
				ffs, f := p.prepare(t)
				if len(ffs.record()) != start {
					t.Fatalf("the preparation made %d operations, and %d before", len(ffs.record()), start)
				}
				ffs.failAt = start + i
				var beforeState *State
				if f.e != nil {
					beforeState = f.e.state
				}
				err := p.call(f)
				got := ffs.record()
				if got[start+i] != op {
					t.Fatalf("the operation %d is %s, and was %s without a failure", i, got[start+i], op)
				}
				if mark := markOf(op); !errors.Is(err, mark) || !errors.Is(err, errDisk) {
					t.Errorf("a failure of %s returned %v, want the mark %v and the cause", op, err, mark)
				}
				if f.b.count() != 1 || !errors.Is(f.fsys.Err(), errDisk) {
					t.Errorf("a failure of %s broke the FS %d times with %v, want once", op, f.b.count(), f.fsys.Err())
				}
				if later := changesIn(got[start+i+1:]); len(later) != 0 {
					t.Errorf("after a failure of %s, the call changed the disk: %v", op, later)
				}
				if p.name == "a switch" {
					swapped := f.e.state != beforeState
					if swapped != (i > durable) || (f.d.Current() != beforeState) != swapped {
						t.Errorf("after a failure of the operation %d, %s, the switch called swap %t and changed the current state %t; the manifest is durable after the operation %d", i, op, swapped, f.d.Current() != beforeState, durable)
					}
				}
			}
		})
	}
}
