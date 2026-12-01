package harness

import (
	"github.com/osmiadb/osmia/internal/statemachine"
)

// The scenes that the harness counts. A scene is a situation that the harness
// aims at.
const (
	// SceneTableAndStream is a committed entry that has a table change and
	// an event.
	SceneTableAndStream = "entry_with_table_change_and_event"
	// SceneOverlap is an operation that starts while an operation of another
	// worker has started and has not ended.
	SceneOverlap = "operations_overlap"
	// SceneUnknown is an operation whose outcome is unknown.
	SceneUnknown = "outcome_unknown"
	// SceneFail is an operation that Append refused.
	SceneFail = "append_refused"
	// SceneSameLeaderTime is a committed entry with the leader time of the
	// entry before it.
	SceneSameLeaderTime = "same_leader_time"
)

// The scenes of the faults. The harness counts them from what it injects,
// and from the trace of the disk of a child process.
const (
	// SceneKillInGroupCommit is a kill with SIGKILL after the WAL wrote a
	// frame, and before the sync of the frame returned.
	SceneKillInGroupCommit = "kill_after_write_before_fsync"
	// SceneTornTailCut is a start of the WAL that cuts the torn tail of its
	// last segment.
	SceneTornTailCut = "torn_wal_tail_cut"
	// SceneStopOnFailedSync is a stop with write_failed after a sync that
	// failed.
	SceneStopOnFailedSync = "stop_on_failed_fsync"
	// SceneStopOnWriteError is a stop with write_failed after a write with
	// an I/O error.
	SceneStopOnWriteError = "stop_on_write_io_error"
	// SceneStopOnChecksum is a stop with data_corrupted after a change of a
	// bit of a committed WAL frame, whose checksum then does not match.
	SceneStopOnChecksum = "stop_on_checksum_mismatch"
	// SceneStopOnReadError is a stop with data_corrupted after a read with
	// an I/O error.
	SceneStopOnReadError = "stop_on_read_io_error"
	// SceneClockBack is a reading of the clock under the leader clock that
	// is before the reading before it.
	SceneClockBack = "os_clock_goes_back"
	// SceneKillInCheckpoint is a kill with SIGKILL in the middle of a
	// checkpoint: at a write, a sync, or a rename of the checkpoint file of
	// the State Machine or of the snapshot file of the WAL, or at the
	// removal of a WAL segment after the snapshot.
	SceneKillInCheckpoint = "kill_in_checkpoint"
)

// SceneNames are the names of the scenes that CountScenes counts.
var SceneNames = []string{SceneTableAndStream, SceneOverlap, SceneUnknown, SceneFail, SceneSameLeaderTime}

// FaultSceneNames are the names of the scenes of the faults.
var FaultSceneNames = []string{
	SceneKillInGroupCommit, SceneTornTailCut, SceneStopOnFailedSync, SceneStopOnWriteError,
	SceneStopOnChecksum, SceneStopOnReadError, SceneClockBack, SceneKillInCheckpoint,
}

// Scenes holds the number of times that each scene happened in a run.
type Scenes map[string]uint64

// Add adds the counts of o to s.
func (s Scenes) Add(o Scenes) {
	for name, n := range o {
		s[name] += n
	}
}

// Missing returns the names in names of the scenes that did not happen.
func (s Scenes) Missing(names []string) []string {
	var out []string
	for _, name := range names {
		if s[name] == 0 {
			out = append(out, name)
		}
	}
	return out
}

// CountScenes counts the scenes of a run from its history h and its commits.
func CountScenes(h []Event, commits []Commit) Scenes {
	s := Scenes{}
	for _, name := range SceneNames {
		s[name] = 0
	}
	// running holds the worker of each operation that has started and has
	// not ended.
	running := map[int]int{}
	for _, ev := range h {
		if ev.Type != typeInvoke {
			delete(running, ev.Op)
			switch Outcome(ev.Type) {
			case Unknown:
				s[SceneUnknown]++
			case Fail:
				s[SceneFail]++
			case OK:
			}
			continue
		}
		for _, w := range running {
			if w != ev.Worker {
				s[SceneOverlap]++
				break
			}
		}
		running[ev.Op] = ev.Worker
	}
	// An operation that has no end in the history has an unknown outcome.
	s[SceneUnknown] += uint64(len(running))

	// prev is the entry of the commit before, when it is an entry.
	var prev *statemachine.Entry
	for _, c := range commits {
		e, err := statemachine.DecodeEntry(c.LSN, c.Data)
		if err != nil {
			prev = nil
			continue
		}
		var table, stream bool
		for _, eff := range e.Effects {
			switch eff.(type) {
			case statemachine.TablePut, statemachine.TableDelete, statemachine.TableDeleteRange:
				table = true
			case statemachine.StreamAppend:
				stream = true
			}
		}
		if table && stream {
			s[SceneTableAndStream]++
		}
		if prev != nil && e.LeaderTime.Equal(prev.LeaderTime) {
			s[SceneSameLeaderTime]++
		}
		prev = &e
	}
	return s
}
