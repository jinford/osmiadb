//go:build osmiatest

package engine

import (
	"errors"
	"fmt"
	"maps"
	"syscall"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// faultCase is a step of the tests of the failures of the value files: the
// fixed values, the state before the step, the step, and the contents that
// the disk holds before the step and after it.
type faultCase struct {
	fixed base.Fixed
	// classes are the classes of the operations that the test fails.
	classes []vfs.Class
	// setup makes the state before the step, and returns the contents
	// before and after it.
	setup func(t *testing.T, e *Engine) (before, after map[string]string)
	run   func(e *Engine) error
}

// failEach fails each operation of each class of c, one at a time, in the
// step of c. The step returns the error with the mark of its kind, the
// engine breaks, the owner hears of it once, and no later operation reaches
// the disk (SE-10). An engine that opens on the disk afterwards holds the
// contents before the step or after it.
func failEach(t *testing.T, c faultCase) {
	t.Helper()
	for _, class := range c.classes {
		mark := diskerr.ErrWriteFailed
		if class == vfs.ClassRead {
			mark = diskerr.ErrDataCorrupted
		}
		// The run with no failure counts the operations of the class.
		d := newFaultDisk(vfs.NewMem(), class, 0)
		e := mustOpen(t, options(d.fs, c.fixed, nil))
		c.setup(t, e)
		d.inj.set(true)
		if err := c.run(e); err != nil {
			t.Fatal(err)
		}
		d.inj.set(false)
		places := d.inj.count()
		if places == 0 {
			t.Fatalf("the step made no operation of the class %s", class)
		}
		t.Logf("the step makes %d operations of the class %s", places, class)
		for i := 1; i <= places; i++ {
			t.Run(fmt.Sprintf("%s %d", class, i), func(t *testing.T) {
				d := newFaultDisk(vfs.NewMem(), class, i)
				b := &breaks{}
				atBreak := -1
				b.at = func() { atBreak = len(d.rec.Ops()) }
				e, err := Open(options(d.fs, c.fixed, b))
				if err != nil {
					t.Fatal(err)
				}
				before, after := c.setup(t, e)
				d.inj.set(true)
				err = c.run(e)
				if !errors.Is(err, mark) || !errors.Is(err, syscall.EIO) {
					t.Fatalf("the step = %v, want the failed %s with the mark %v", err, class, mark)
				}
				if d.inj.failed == "" || atBreak < 0 {
					t.Fatal("no operation failed, or the owner did not hear of the break")
				}
				checkBroken(t, e, d, b, err, atBreak)
				d.inj.set(false)
				e2 := mustOpen(t, options(d.rec, c.fixed, nil))
				got, err := contents(e2)
				if err != nil {
					t.Fatal(err)
				}
				if !maps.Equal(got, before) && !maps.Equal(got, after) {
					t.Fatalf("after the failure, the disk holds %v, want the contents before or after the step", got)
				}
			})
		}
	}
}

// stepOnce runs one step, which must run.
func stepOnce(e *Engine) error {
	ran, err := e.Step()
	if err == nil && !ran {
		err = errors.New("no step ran")
	}
	return err
}

// TestAFailureAtEachPlaceOfAFlushOfValueFilesBreaksTheEngine fails each
// write and each sync of a flush that writes two value files of one group,
// and a data file with their references.
func TestAFailureAtEachPlaceOfAFlushOfValueFilesBreaksTheEngine(t *testing.T) {
	f := valueFixed()
	f.ValueFileSizeTarget = 64
	failEach(t, faultCase{
		fixed:   f,
		classes: []vfs.Class{vfs.ClassWrite, vfs.ClassSync},
		setup: func(t *testing.T, e *Engine) (before, after map[string]string) {
			ops := sets(keysOf("a", 6), 'v', 8)
			mustWrite(t, e, "", ops...)
			if err := e.Freeze(); err != nil {
				t.Fatal(err)
			}
			return map[string]string{}, bigValues(map[string]string{}, ops...)
		},
		run: stepOnce,
	})
}

// valueFaultSetup returns the setup of a rewrite of the value file of
// valueRewriteState with the keys of replaced replaced.
func valueFaultSetup(replaced ...string) func(t *testing.T, e *Engine) (before, after map[string]string) {
	return func(t *testing.T, e *Engine) (before, after map[string]string) {
		_, _, want := valueRewriteState(t, e, replaced...)
		return want, want
	}
}

// TestAFailureAtEachPlaceOfACopyOfAValueFileBreaksTheEngine fails each
// write, each sync, and each read of a rewrite that copies the live values
// of a value file into a new one: the reads of the liveness, of the copy,
// and of the checks of the test-only build.
func TestAFailureAtEachPlaceOfACopyOfAValueFileBreaksTheEngine(t *testing.T) {
	failEach(t, faultCase{
		fixed:   valueFixed(),
		classes: []vfs.Class{vfs.ClassWrite, vfs.ClassSync, vfs.ClassRead},
		setup:   valueFaultSetup(keysOf("a", 4)...),
		run:     func(e *Engine) error { return runValueRewrite(e, 1, 8) },
	})
}

// TestAFailureAtEachPlaceOfADissolveBreaksTheEngine fails each write, each
// sync, and each read of a rewrite that dissolves a value file into a new
// run of level 0.
func TestAFailureAtEachPlaceOfADissolveBreaksTheEngine(t *testing.T) {
	failEach(t, faultCase{
		fixed:   valueFixed(),
		classes: []vfs.Class{vfs.ClassWrite, vfs.ClassSync, vfs.ClassRead},
		setup:   valueFaultSetup(keysOf("a", 7)...),
		run:     func(e *Engine) error { return runValueRewrite(e, 1, 8) },
	})
}

// TestAFailureAtEachPlaceOfAMergeOfValueFilesBreaksTheEngine fails each
// write, each sync, and each read of a merge of level 0 that copies
// references and writes a value file of large values that its inputs hold.
func TestAFailureAtEachPlaceOfAMergeOfValueFilesBreaksTheEngine(t *testing.T) {
	failEach(t, faultCase{
		fixed:   mergeValueFixed(),
		classes: []vfs.Class{vfs.ClassWrite, vfs.ClassSync, vfs.ClassRead},
		setup: func(t *testing.T, e *Engine) (before, after map[string]string) {
			refs := sets(keysOf("a", 4), 'v', 8)
			inline := sets([]string{"b1", "b3"}, 'v', 10)
			flushOnce(t, e, append(refs, inline...)...)
			newer := append(sets([]string{"a2"}, 'w', 8), sets([]string{"b2", "b4"}, 'v', 10)...)
			flushOnce(t, e, newer...)
			want := bigValues(bigValues(map[string]string{}, append(refs, inline...)...), newer...)
			return want, want
		},
		run: stepOnce,
	})
}

// TestAFailedReadOfAValueBreaksTheEngine fails each read of the reads of
// every key of a state whose values are in value files, one at a time, on an
// engine whose caches are empty. The read returns the error with the mark of
// corrupted data, the engine breaks, the owner hears of it once, and no
// operation reaches the disk after it (SE-10).
func TestAFailedReadOfAValueBreaksTheEngine(t *testing.T) {
	mem := vfs.NewMem()
	e := mustOpen(t, options(mem, valueFixed(), nil))
	ops := sets(keysOf("a", 6), 'v', 12)
	flushOnce(t, e, ops...)
	want := bigValues(map[string]string{}, ops...)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	readAll := func(e *Engine) error {
		got, err := contents(e)
		if err == nil && !maps.Equal(got, want) {
			err = fmt.Errorf("the engine holds %v, want %v", got, want)
		}
		return err
	}
	d := newFaultDisk(mem, vfs.ClassRead, 0)
	e = mustOpen(t, options(d.fs, valueFixed(), nil))
	d.inj.set(true)
	if err := readAll(e); err != nil {
		t.Fatal(err)
	}
	places := d.inj.count()
	if places < 10 {
		t.Fatalf("the reads read the disk %d times, want more", places)
	}
	for n := 1; n <= places; n++ {
		t.Run(fmt.Sprintf("read %d", n), func(t *testing.T) {
			d := newFaultDisk(mem, vfs.ClassRead, n)
			b := &breaks{}
			atBreak := -1
			b.at = func() { atBreak = len(d.rec.Ops()) }
			e, err := Open(options(d.fs, valueFixed(), b))
			if err != nil {
				t.Fatal(err)
			}
			d.inj.set(true)
			err = readAll(e)
			if !errors.Is(err, diskerr.ErrDataCorrupted) || !errors.Is(err, syscall.EIO) || atBreak < 0 {
				t.Fatalf("the reads = %v, want the failed read with the mark of corrupted data, and the owner told", err)
			}
			checkBroken(t, e, d, b, e.fs.Err(), atBreak)
		})
	}
}
