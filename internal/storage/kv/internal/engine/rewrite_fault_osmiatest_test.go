//go:build osmiatest

package engine

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// faultRewrite is the state of the tests of the failures of the rewrites: a
// data file of level 3 with three slices, and a data file in a hole between
// two of them, so that the rewrite writes two new files.
var faultRewrite = levelSpecs{
	3: {{
		fileSpec{
			items:  []base.Item{val("a", "3"), val("b", "3"), val("c", "x"), val("d", "3"), mark("e"), val("f", "x"), val("g", "3")},
			ranges: []base.Range{keyRange("a", "c"), keyRange("d", "f"), keyRange("g", "g\x00")},
		},
		file(val("c", "other")),
	}},
	5: {{file(val("e", "5"))}},
}

// TestAFailureAtEachPlaceOfARewriteBreaksTheEngine fails each write, then
// each sync, then each read of a rewrite, one at a time. The step returns
// the error with the mark of its kind, the engine breaks, the owner hears of
// it once, and no later operation reaches the disk (SE-10). An engine that
// opens on the disk afterwards holds the state before the step or after it,
// which read the same.
func TestAFailureAtEachPlaceOfARewriteBreaksTheEngine(t *testing.T) {
	want := map[string]string{"a": "3", "b": "3", "c": "other", "d": "3", "g": "3"}
	for _, class := range []vfs.Class{vfs.ClassWrite, vfs.ClassSync, vfs.ClassRead} {
		mark := diskerr.ErrWriteFailed
		if class == vfs.ClassRead {
			mark = diskerr.ErrDataCorrupted
		}
		// The run with no failure counts the operations of the class.
		d := newFaultDisk(vfs.NewMem(), class, 0)
		e := mustOpen(t, options(d.fs, mergeFixed(), nil))
		n := layout(t, e, faultRewrite)
		gen := e.current().Generation()
		d.inj.set(true)
		if err := runRewrite(e, n[3][0][0]); err != nil {
			t.Fatal(err)
		}
		d.inj.set(false)
		if e.current().Generation() != gen+1 || len(e.current().Runs(3)[0].Files()) != 3 {
			t.Fatal("the rewrite was not one step that wrote two new files")
		}
		places := d.inj.count()
		if places < 2 {
			t.Fatalf("the rewrite made %d operations of the class %s, want more", places, class)
		}
		t.Logf("the rewrite makes %d operations of the class %s", places, class)
		for i := 1; i <= places; i++ {
			t.Run(fmt.Sprintf("%s %d", class, i), func(t *testing.T) {
				d := newFaultDisk(vfs.NewMem(), class, i)
				b := &breaks{}
				atBreak := -1
				b.at = func() { atBreak = len(d.rec.Ops()) }
				e, err := Open(options(d.fs, mergeFixed(), b))
				if err != nil {
					t.Fatal(err)
				}
				n := layout(t, e, faultRewrite)
				d.inj.set(true)
				err = runRewrite(e, n[3][0][0])
				if !errors.Is(err, mark) || !errors.Is(err, syscall.EIO) {
					t.Fatalf("the rewrite = %v, want the failed %s with the mark %v", err, class, mark)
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
				mustContain(t, e2, want, "e", "f")
			})
		}
	}
}
