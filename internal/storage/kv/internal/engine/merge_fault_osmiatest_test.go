//go:build osmiatest

package engine

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
)

// faultMerges are the states of the tests of the failures of the merges, and
// the contents that they hold: a merge of level 0 that rewrites some data
// files and moves others, and a push-down that rewrites a data file with the
// data files of the next level that it overlaps.
var faultMerges = []struct {
	name  string
	st    step
	specs levelSpecs
	want  map[string]string
}{
	{
		name: "merge of level 0",
		st:   mergeLevel0,
		specs: levelSpecs{
			0: {{file(val("a", "0"), val("b", "0"), val("c", "0"))}, {file(val("b", "1"), mark("c"), val("d", "1"))}, {file(val("x", "2"))}},
			6: {{file(val("a", "6"), val("e", "6")), file(val("y", "6"))}},
		},
		want: map[string]string{"a": "0", "b": "1", "d": "1", "e": "6", "x": "2", "y": "6"},
	},
	{
		name: "push-down",
		st:   pushDown(3),
		specs: levelSpecs{
			3: {{file(val("a", "3"), mark("b"), val("c", "3"), val("d", "3"))}},
			4: {{file(val("a", "4"), val("b", "4")), file(val("d", "4"), val("e", "4"))}},
			6: {{file(val("b", "6"))}},
		},
		want: map[string]string{"a": "3", "c": "3", "d": "3", "e": "4"},
	},
}

// TestAFailureAtEachPlaceOfAMergeBreaksTheEngine fails each write, then each
// sync, then each read of a merge of level 0 and of a push-down, one at a
// time. The step returns the error with the mark of its kind, the engine
// breaks, the owner hears of it once, and no later operation reaches the disk
// (SE-10). An engine that opens on the disk afterwards holds the state before
// the step or after it, which read the same.
func TestAFailureAtEachPlaceOfAMergeBreaksTheEngine(t *testing.T) {
	for _, m := range faultMerges {
		for _, class := range []vfs.Class{vfs.ClassWrite, vfs.ClassSync, vfs.ClassRead} {
			mark := diskerr.ErrWriteFailed
			if class == vfs.ClassRead {
				mark = diskerr.ErrDataCorrupted
			}
			// The run with no failure counts the operations of the class.
			d := newFaultDisk(vfs.NewMem(), class, 0)
			e := mustOpen(t, options(d.fs, mergeFixed(), nil))
			layout(t, e, m.specs)
			gen := e.current().Generation()
			d.inj.set(true)
			if err := runStep(e, m.st); err != nil {
				t.Fatalf("the %s: %v", m.name, err)
			}
			d.inj.set(false)
			if e.current().Generation() != gen+1 {
				t.Fatalf("the step of the state of the %s was not one step", m.name)
			}
			places := d.inj.count()
			if places < 3 {
				t.Fatalf("the %s made %d operations of the class %s, want more", m.name, places, class)
			}
			t.Logf("the %s makes %d operations of the class %s", m.name, places, class)
			for n := 1; n <= places; n++ {
				t.Run(fmt.Sprintf("%s %s %d", m.name, class, n), func(t *testing.T) {
					d := newFaultDisk(vfs.NewMem(), class, n)
					b := &breaks{}
					atBreak := -1
					b.at = func() { atBreak = len(d.rec.Ops()) }
					e, err := Open(options(d.fs, mergeFixed(), b))
					if err != nil {
						t.Fatal(err)
					}
					layout(t, e, m.specs)
					d.inj.set(true)
					err = runStep(e, m.st)
					if !errors.Is(err, mark) || !errors.Is(err, syscall.EIO) {
						t.Fatalf("the step = %v, want the failed %s with the mark %v", err, class, mark)
					}
					if d.inj.failed == "" || atBreak < 0 {
						t.Fatal("no operation failed, or the owner did not hear of the break")
					}
					checkBroken(t, e, d, b, err, atBreak)

					d.inj.set(false)
					e2 := mustOpen(t, options(d.rec, mergeFixed(), nil))
					if g := e2.current().Generation(); g != gen && g != gen+1 {
						t.Fatalf("after the failure at %s, the engine opens with the generation %d, want %d or %d", d.inj.failed, g, gen, gen+1)
					}
					mustContain(t, e2, m.want)
				})
			}
		}
	}
}
