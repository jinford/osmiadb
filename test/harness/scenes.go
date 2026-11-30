package harness

import (
	"github.com/jinford/osmiadb/internal/statemachine"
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

// SceneNames are the names of the scenes that CountScenes counts.
var SceneNames = []string{SceneTableAndStream, SceneOverlap, SceneUnknown, SceneFail, SceneSameLeaderTime}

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
			case statemachine.TablePut, statemachine.TableDelete:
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
