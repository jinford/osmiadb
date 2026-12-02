//go:build osmiatest

package manifest

import (
	"errors"
	"fmt"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
	"github.com/osmiadb/osmia/internal/testkit/testworkers"
)

// runScript opens a new directory on a Recording of an empty disk, with the
// deliberate defects of skip, and runs switches with new files, dropped
// files, a move of runs, a switch with no new file, holds that keep dropped
// files, and their releases. It records the durable state after each call.
func runScript(t *testing.T, skip syncSkips) *script {
	t.Helper()
	rec := vfs.NewRecording(vfs.NewMem())
	d, err := open(disk.New(rec, nil), "kv", skip)
	if err != nil {
		t.Fatal(err)
	}
	sc := &script{rec: rec}
	mark := func() { sc.points = append(sc.points, point{end: len(rec.Ops()), state: d.Current()}) }
	mark()
	e := newEngine(d, 30)
	e.mustStep(t, change{data: 2, values: 1, applied: "1"})
	mark()
	h := mustHold(t, d, e.state)
	c, err := d.HoldCopy()
	if err != nil {
		t.Fatal(err)
	}
	e.mustStep(t, change{data: 1, drop: dataNames(e.state)[:1], applied: "2"})
	mark()
	e.mustStep(t, change{toLevel6: true, applied: "3"})
	mark()
	if err := h.Release(); err != nil {
		t.Fatal(err)
	}
	mark()
	if err := c.Release(); err != nil {
		t.Fatal(err)
	}
	mark()
	var values []base.FileName
	for _, f := range e.state.ValueFiles() {
		values = append(values, f.Name)
	}
	e.mustStep(t, change{values: 1, drop: values, applied: "4"})
	mark()
	var all []base.FileName
	for _, f := range e.state.Files() {
		all = append(all, f.Name)
	}
	e.mustStep(t, change{drop: all})
	mark()
	e.mustStep(t, change{data: 2, applied: "5"})
	mark()
	mustClose(t, d)
	return sc
}

// checkEveryStop checks a stop at each boundary of the script, and returns
// the failure of the first boundary that fails.
func (sc *script) checkEveryStop(o stopOptions) error {
	return testworkers.Each(len(sc.rec.Ops())+1, func(b int) error { return sc.checkStop(b, o) })
}

// TestAStopAtEachBoundaryLeavesTheOldOrTheNewState stops the disk at each
// boundary of the opens and the switches of a script, with each fate, and
// with no rule for the order of the changes of the names in a directory. The
// open after the stop returns exactly the state before the call that ran, or
// exactly the state after it, and leaves only the files of that state. A
// second stop at each boundary of that open, and a third open, give the same
// state.
func TestAStopAtEachBoundaryLeavesTheOldOrTheNewState(t *testing.T) {
	sc := runScript(t, syncSkips{})
	if err := sc.checkEveryStop(stopOptions{random: 16, second: true}); err != nil {
		t.Fatal(err)
	}
	t.Logf("the script has %d boundaries", len(sc.rec.Ops())+1)
}

// TestTheStopTestFindsEachMissingSync runs the script with one sync of the
// open or of the switch left out. The stop test fails for each.
func TestTheStopTestFindsEachMissingSync(t *testing.T) {
	cases := []struct {
		name  string
		point syncPoint
	}{
		{"the sync of the parent at the open", syncParent},
		{"the sync of the directory after the renames of the new files", syncRenamed},
		{"the sync of the directory after the rename of the manifest", syncSwitched},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sc := runScript(t, syncSkips{points: map[syncPoint]bool{c.point: true}})
			err := sc.checkEveryStop(stopOptions{random: 8})
			if err == nil {
				t.Fatal("the stop test passed with the sync left out")
			}
			t.Logf("the stop test reports: %v", err)
		})
	}
}

// errStopped is the error of each change of the disk after the process
// stopped.
var errStopped = errors.New("the process stopped")

// TestAnOpenAfterAStopOfTheProcessMakesItsStateDurable stops the process at
// each change of the disk of a switch, while the operating system keeps
// what the process did. An open on that disk returns the old or the new
// state. Then the power fails at each boundary of the open and after it: the
// open after that returns the same state as the open that returned, because
// the open made its state durable before it returned.
func TestAnOpenAfterAStopOfTheProcessMakesItsStateDurable(t *testing.T) {
	if err := checkProcessStops(syncSkips{}); err != nil {
		t.Fatal(err)
	}
}

// TestTheProcessStopTestFindsAnOpenThatDoesNotSync leaves out the sync of the
// open before it removes files. The test of a stop of the process fails.
func TestTheProcessStopTestFindsAnOpenThatDoesNotSync(t *testing.T) {
	err := checkProcessStops(syncSkips{points: map[syncPoint]bool{syncOpened: true}})
	if err == nil {
		t.Fatal("the test of a stop of the process passed with the sync of the open left out")
	}
	t.Logf("the test reports: %v", err)
}

// checkProcessStops stops the process at each change and sync of a switch,
// and checks the opens after it, with the deliberate defects of skip in the
// open after the stop of the process.
func checkProcessStops(skip syncSkips) error {
	// The number of the changes and the syncs of the switch.
	n, err := processStop(-1, skip)
	if err != nil {
		return err
	}
	return testworkers.Each(n+1, func(k int) error {
		_, err := processStop(k, skip)
		return err
	})
}

// processStop runs a switch that the process stops at its change or sync k,
// or does not stop when k is -1, and checks the opens after it. It returns
// the number of the changes and the syncs of the switch.
func processStop(k int, skip syncSkips) (int, error) {
	rec := vfs.NewRecording(vfs.NewMem())
	armed, count := false, 0
	fault := vfs.NewFault(rec, func(vfs.Class, string) error {
		if !armed {
			return nil
		}
		count++
		if k >= 0 && count > k {
			return errStopped
		}
		return nil
	})
	d, err := Open(disk.New(fault, nil), "kv")
	if err != nil {
		return 0, err
	}
	e := newEngine(d, 40)
	if err := e.step(change{data: 2, values: 1, applied: "1"}); err != nil {
		return 0, err
	}
	old := e.state
	h, err := d.Hold(old)
	if err != nil {
		return 0, err
	}
	armed = true
	next, news, err := e.next(change{data: 1, drop: dataNames(old)[:1], applied: "2"})
	if err == nil {
		err = d.Switch(next, news, func() { e.state = next })
	}
	if k < 0 {
		if err != nil {
			return 0, err
		}
		return count, errors.Join(h.Release(), d.Close())
	}
	if err != nil && !errors.Is(err, errStopped) {
		return 0, fmt.Errorf("the switch stopped at the change %d with %w", k, err)
	}
	// The process ends: its lock goes, and nothing else runs.
	if err := d.lock.Close(); err != nil && !errors.Is(err, errStopped) {
		return 0, err
	}
	allowed := []*State{old}
	if next != nil {
		allowed = append(allowed, next)
	}
	start := len(rec.Ops())
	d2, err := open(disk.New(rec, nil), "kv", skip)
	if err != nil {
		return 0, fmt.Errorf("the open after a stop of the process at the change %d: %w", k, err)
	}
	got := d2.Current()
	if err := d2.Close(); err != nil {
		return 0, err
	}
	end := len(rec.Ops())
	ops := rec.Ops()
	for b := start; b <= end; b++ {
		want := allowed
		if b == end {
			want = []*State{got}
		}
		for _, f := range fates(ops, b, 4) {
			disk1, err := rec.Crash(b, f.crash)
			if err != nil {
				return 0, err
			}
			if _, _, err := reopen(disk1, want); err != nil {
				return 0, fmt.Errorf("a stop of the process at the change %d of a switch, an open that returned the generation %d, and a power loss at the boundary %d, after %s, with the fate %q: %w",
					k, got.Generation(), b, describe(ops, b), f.name, err)
			}
		}
	}
	return count, nil
}
