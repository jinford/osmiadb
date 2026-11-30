// Package statemachine is the State Machine. It applies the committed
// entries that the Log Layer passes to it, in LSN order, to the Table / State
// layer and to the Stream layer.
//
// The State Machine is deterministic. The same entries in the same order
// build the same state on every node and in every run, so the package reads
// no clock, no random source, and no environment. It starts no goroutine,
// waits in no select, and ranges over no map without sorting its keys first.
// The lint configuration and tools/detcheck check these rules.
package statemachine

import (
	"fmt"
	"time"
)

// Snapshot is the state at one LSN. The State Machine writes it. The Log
// Layer keeps it, and passes it to a State Machine that starts before its
// LSN.
type Snapshot struct {
	// LSN is the LSN of the last entry in the state.
	LSN LSN
	// Data is what the State Machine needs to restore the state. The Log
	// Layer does not read it.
	Data []byte
}

// Machine is the State Machine. It holds the Table / State layer and the
// Stream layer in memory. A Machine is not safe for concurrent use. The Log
// Layer calls it from one goroutine.
type Machine struct {
	applied    LSN
	leaderTime time.Time
	table      map[string][]byte
	streams    map[StreamID][][]byte
}

// New returns a Machine with the empty state, before the first entry.
func New() *Machine {
	return &Machine{table: map[string][]byte{}, streams: map[StreamID][][]byte{}}
}

// AppliedLSN returns the LSN of the last entry that the Machine applied, or
// 0 before the first entry.
func (m *Machine) AppliedLSN() LSN { return m.applied }

// LeaderTime returns the leader time of the last entry that the Machine
// applied, or the zero time before the first entry.
func (m *Machine) LeaderTime() time.Time { return m.leaderTime }

// Apply applies the committed entry at lsn, which EncodeEntry encoded in
// data. lsn must follow the LSN of the last entry that the Machine applied.
// Apply changes the state only when it succeeds, so an entry that fails
// leaves no effect.
//
// Apply fails when lsn does not follow, when data is not an entry that this
// build can apply, when the leader time goes back, or when a StreamAppend
// does not start at the end of its stream. Each of these is a defect in the
// leader or in the Log Layer, or data that the disk did not keep.
func (m *Machine) Apply(lsn LSN, data []byte) error {
	if lsn != m.applied+1 {
		return fmt.Errorf("apply the entry at LSN %d: the state machine applied up to LSN %d, so the next entry is at LSN %d", lsn, m.applied, m.applied+1)
	}
	e, err := DecodeEntry(lsn, data)
	if err != nil {
		return err
	}
	if err := m.check(e); err != nil {
		return fmt.Errorf("apply the entry at LSN %d: %w", lsn, err)
	}
	for _, eff := range e.Effects {
		switch eff := eff.(type) {
		case TablePut:
			m.table[string(eff.Key)] = eff.Value
		case TableDelete:
			delete(m.table, string(eff.Key))
		case StreamAppend:
			if len(eff.Events) > 0 {
				m.streams[eff.Stream] = append(m.streams[eff.Stream], eff.Events...)
			}
		}
	}
	m.applied = lsn
	m.leaderTime = e.LeaderTime
	return nil
}

// check reports why e cannot follow the state, before Apply changes the
// state.
func (m *Machine) check(e Entry) error {
	if e.LeaderTime.Before(m.leaderTime) {
		return fmt.Errorf("the leader time %s is before the leader time %s of the entry at LSN %d", e.LeaderTime.Format(time.RFC3339Nano), m.leaderTime.Format(time.RFC3339Nano), m.applied)
	}
	// lengths holds the number of events of each stream that an earlier
	// effect of e appends to.
	lengths := map[StreamID]uint64{}
	for i, eff := range e.Effects {
		switch eff := eff.(type) {
		case TablePut, TableDelete:
		case StreamAppend:
			n, ok := lengths[eff.Stream]
			if !ok {
				n = uint64(len(m.streams[eff.Stream]))
			}
			if eff.Position != n {
				return fmt.Errorf("effect %d of %d appends to stream %d at position %d, and the stream has %d events", i, len(e.Effects), eff.Stream, eff.Position, n)
			}
			lengths[eff.Stream] = n + uint64(len(eff.Events))
		default:
			return fmt.Errorf("effect %d of %d has the type %T, which is not an effect", i, len(e.Effects), eff)
		}
	}
	return nil
}

// Restore replaces the state with the state of s. It fails, and leaves the
// state as it is, because this build has no encoding of the state in a
// snapshot.
func (m *Machine) Restore(s Snapshot) error {
	return fmt.Errorf("restore the snapshot at LSN %d: the state machine has no encoding of the state in a snapshot", s.LSN)
}
