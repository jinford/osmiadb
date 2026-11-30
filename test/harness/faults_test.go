package harness_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jinford/osmiadb/test/harness"
)

// restartFromTheCheckpoint is the life after a kill: it replays the data
// directory, and starts the State Machine at the checkpoint that the killed
// life left.
var restartFromTheCheckpoint = harness.Life{StateOnDisk: true, KeepState: true}

// wantKilled fails the test unless a kill ended the life with the load, and
// the restart built the state of the replay from the empty state again from
// the checkpoint.
func wantKilled(t *testing.T, res *harness.Result) {
	t.Helper()
	if res.Killed != 1 || res.Stop.Stopped {
		t.Errorf("a kill ended %d lives, and the run kept the stop %+v, want 1 kill and no stop", res.Killed, res.Stop)
	}
	if len(res.Replays) != 2 || res.Replays[1].Path != harness.PathCheckpoint || res.Replays[1].State != res.Replays[0].State {
		t.Errorf("the restart built %+v, want the state of the %s again on the path %s", res.Replays, harness.PathEmpty, harness.PathCheckpoint)
	}
}

// unknownOps returns the number of the operations whose outcome is unknown.
func unknownOps(t *testing.T, res *harness.Result) int {
	t.Helper()
	ops, err := harness.Ops(res.History)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, op := range ops {
		if op.Outcome == harness.Unknown {
			n++
		}
	}
	return n
}

// TestKillAtTheSyncOfAFrame kills the process after the WAL wrote a frame,
// and before the sync of the frame. The operation of the frame has an
// unknown outcome. The restart starts the State Machine at its checkpoint,
// and the checks pass.
func TestKillAtTheSyncOfAFrame(t *testing.T) {
	fromCheckpoint := false
	for _, frame := range []int{1, 10, 20} {
		res := runLives(t, []harness.Life{
			{Load: true, StateOnDisk: true, Checkpoint: 2, Kill: &harness.Kill{FrameSync: frame}},
			restartFromTheCheckpoint,
		})
		wantKilled(t, res)
		if got := res.Scenes[harness.SceneKillInGroupCommit]; got != 1 {
			t.Errorf("the kill at the sync of frame %d counted the scene %s %d times, want 1", frame, harness.SceneKillInGroupCommit, got)
		}
		if unknownOps(t, res) == 0 {
			t.Errorf("the kill at the sync of frame %d left no operation with an unknown outcome", frame)
		}
		fromCheckpoint = fromCheckpoint || res.Replays[len(res.Replays)-1].From > 0
	}
	if !fromCheckpoint {
		t.Error("no restart started the State Machine at a checkpoint after LSN 0")
	}
}

// TestKillAtAnEventOfTheHistory kills the process when the history has a
// number of events. The history of the run ends there.
func TestKillAtAnEventOfTheHistory(t *testing.T) {
	res := runLives(t, []harness.Life{
		{Load: true, StateOnDisk: true, Checkpoint: 3, Kill: &harness.Kill{Events: 9}},
		restartFromTheCheckpoint,
	})
	wantKilled(t, res)
	if len(res.History) != 9 {
		t.Errorf("the history has %d events, want the 9 events before the kill", len(res.History))
	}
}

// TestKillAtATime kills the process at a time from the start of the life.
// A kill at a point that the life does not reach lands after the end of the
// life.
func TestKillAtATime(t *testing.T) {
	for _, k := range []harness.Kill{{}, {After: 3 * time.Millisecond}, {FrameSync: 1 << 30}} {
		res := runLives(t, []harness.Life{
			{Load: true, StateOnDisk: true, Checkpoint: 5, Kill: &k},
			restartFromTheCheckpoint,
		})
		wantKilled(t, res)
	}
}

// TestStopCheckOnAChangedBitOfACommittedFrame changes a bit of a committed
// WAL frame: of a frame before the last one, and of the last one, in a way
// that a crash cannot explain. The checksum of the frame does not match, so
// the DB stops with data_corrupted at each start after the change. It does
// not take the last frame for a torn tail.
func TestStopCheckOnAChangedBitOfACommittedFrame(t *testing.T) {
	for _, last := range []bool{false, true} {
		for seed := range uint64(2) {
			t.Run(fmt.Sprintf("last=%t/seed=%d", last, seed), func(t *testing.T) {
				t.Parallel()
				res := runLives(t, []harness.Life{
					{Load: true},
					{},
					{Flip: &harness.Flip{Last: last, Seed: seed}, Want: "data_corrupted"},
					{Want: "data_corrupted"},
				})
				wantStop(t, res, "data_corrupted")
				if got := res.Scenes[harness.SceneStopOnChecksum]; got != 1 {
					t.Errorf("the change of a bit of the frame counted the scene %s %d times, want 1", harness.SceneStopOnChecksum, got)
				}
				if got := res.Stop.Lines[len(res.Stop.Lines)-1].Text; !strings.Contains(got, "checksum") {
					t.Errorf("the line of the stop is %s, want a checksum that does not match", got)
				}
			})
		}
	}
	t.Cleanup(func() {
		if !t.Failed() {
			t.Log("covers invariant EL-3")
		}
	})
}

// TestRunFaultsInjectsTheClockJumps runs the clock jumps of a run of the
// faults. The clock under the leader clock goes back, and the leader times
// of the committed entries do not (TX-7).
func TestRunFaultsInjectsTheClockJumps(t *testing.T) {
	size := harness.Size{ClockJumps: 4}
	rep := runFaults(t, 7, size)
	if rep.Injected[harness.FaultClock] != size.ClockJumps || rep.Scenes[harness.SceneClockBack] == 0 {
		t.Errorf("the run injected %v, and counted the scenes %v, want %d clock jumps and the scene %s", rep.Injected, rep.Scenes, size.ClockJumps, harness.SceneClockBack)
	}
	if !t.Failed() {
		t.Log("covers invariant TX-7")
	}
}

// TestRunFaultsRefusesANegativeSize checks that a run of the faults refuses a
// size that it cannot run, before it runs anything.
func TestRunFaultsRefusesANegativeSize(t *testing.T) {
	root := t.TempDir()
	if rep, err := harness.RunFaults(t.Context(), harness.FaultConfig{Seed: 1, Root: root, Size: harness.Size{Kills: -1}}); err == nil {
		t.Fatalf("RunFaults = %+v, want an error", rep)
	}
	emptyDir(t, root)
}
