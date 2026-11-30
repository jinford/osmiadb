// Package statemachine is the State Machine. It applies the committed
// entries that the Log Layer passes to it, in LSN order, to the Table / State
// layer and to the Stream layer.
//
// The State Machine is deterministic. The same entries in the same order
// build the same state on every node and in every run, so the package reads
// no clock, no random source, and no environment. It starts no goroutine,
// waits in no select, and ranges over no map without sorting its keys first.
// The lint configuration and tools/detcheck check these rules. The two layers
// do the I/O: the Table / State layer is a kv.Store, and the Stream layer is
// a stream.Store.
package statemachine

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/jinford/osmiadb/internal/gen/internalv1"
	"github.com/jinford/osmiadb/internal/storage/kv"
	"github.com/jinford/osmiadb/internal/storage/stream"
	"github.com/jinford/osmiadb/internal/testport"
	"github.com/jinford/osmiadb/internal/vfs"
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

// Start is the point where the state of a Machine starts: the last entry in
// the state. The zero Start is the empty state, before the first entry.
type Start struct {
	// LSN is the LSN of the last entry in the state.
	LSN LSN
	// LeaderTime is the leader time of that entry.
	LeaderTime time.Time
}

// Machine is the State Machine. A Machine is not safe for concurrent use. The
// Log Layer calls it from one goroutine.
type Machine struct {
	tables     kv.Store
	streams    *stream.Store
	applied    LSN
	leaderTime time.Time
	// failed holds the error of a write to a layer that failed. The layers
	// can then hold a part of an entry, so the Machine applies no more
	// entries.
	failed error
}

// The directories of the two layers, in the directory that Open gets.
const (
	tablesDir  = "kv"
	streamsDir = "streams"
)

// Open opens the two layers in the directory dir on fsys, and returns a
// Machine on them whose state starts at at, as New does. It makes the
// layers when dir holds none.
func Open(fsys vfs.FS, dir string, at Start) (*Machine, error) {
	tables, err := kv.Open(fsys, filepath.Join(dir, tablesDir))
	if err != nil {
		return nil, err
	}
	streams, err := stream.Open(fsys, filepath.Join(dir, streamsDir), stream.Options{})
	if err != nil {
		return nil, errors.Join(err, tables.Close())
	}
	m, err := New(tables, streams, at)
	if err != nil {
		return nil, errors.Join(err, streams.Close(), tables.Close())
	}
	return m, nil
}

// New returns a Machine on the two layers, whose state holds the entries up
// to at.LSN. The Machine owns the layers, and Close closes them. When New
// fails, the caller keeps the layers.
//
// The Stream layer must hold the events of the entries up to at.LSN, and no
// more. The Table / State layer can also hold the writes of entries after
// at.LSN, up to the entry that its applied record names, because it can
// write its data to the disk at any time. Apply then writes those entries a
// second time. Each write gives an absolute value, so the second write leaves
// the state that the first one left.
//
// New fails when the applied record of the Table / State layer names an
// entry before at.LSN, because the layer then lost writes.
func New(tables kv.Store, streams *stream.Store, at Start) (*Machine, error) {
	record, err := tables.Applied()
	if err != nil {
		return nil, fmt.Errorf("start the state machine at LSN %d: %w", at.LSN, err)
	}
	var written LSN
	if record != nil {
		var msg internalv1.AppliedRecord
		if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(record, &msg); err != nil {
			return nil, fmt.Errorf("start the state machine at LSN %d: the applied record of the table / state layer is not valid: %w", at.LSN, err)
		}
		written = LSN(msg.GetLsn())
	}
	if written < at.LSN {
		return nil, fmt.Errorf("start the state machine at LSN %d: the table / state layer has the writes of the entries up to LSN %d, so it lost writes", at.LSN, written)
	}
	return &Machine{tables: tables, streams: streams, applied: at.LSN, leaderTime: at.LeaderTime}, nil
}

// AppliedLSN returns the LSN of the last entry that the Machine applied, or
// 0 before the first entry.
func (m *Machine) AppliedLSN() LSN { return m.applied }

// LeaderTime returns the leader time of the last entry that the Machine
// applied, or the zero time before the first entry.
func (m *Machine) LeaderTime() time.Time { return m.leaderTime }

// Apply applies the committed entry at lsn, which EncodeEntry encoded in
// data. lsn must follow the LSN of the last entry that the Machine applied.
// Apply writes the table changes of the entry to the Table / State layer as
// one batch, with an applied record that names lsn, and the events to the
// Stream layer.
//
// Apply fails, and leaves the state as it is, when lsn does not follow, when
// data is not an entry that this build can apply, when the leader time goes
// back, or when a StreamAppend does not start at the end of its stream. Each
// of these is a defect in the leader or in the Log Layer, or data that the
// disk did not keep.
//
// Apply also fails when a write to a layer fails. Then the layers can hold a
// part of the entry, so the Machine refuses every later entry. A Machine
// that starts again from a point before the entry builds the state again.
func (m *Machine) Apply(lsn LSN, data []byte) error {
	if m.failed != nil {
		return fmt.Errorf("apply the entry at LSN %d: the state machine stopped, because a write of the entry at LSN %d failed: %w", lsn, m.applied+1, m.failed)
	}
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
	record, err := proto.MarshalOptions{Deterministic: true}.Marshal(&internalv1.AppliedRecord{Lsn: uint64(lsn)})
	if err != nil {
		return fmt.Errorf("apply the entry at LSN %d: encode the applied record: %w", lsn, err)
	}
	if err := m.write(e, record); err != nil {
		m.failed = err
		return fmt.Errorf("apply the entry at LSN %d: %w", lsn, err)
	}
	m.applied = lsn
	m.leaderTime = e.LeaderTime
	return nil
}

// The defect switches of the State Machine. Each one makes every Machine of
// the process write the same wrong state, so a replay through a Machine
// builds that wrong state too, and only a check that does not use a Machine
// sees it.
const (
	// defectWrongTableValue writes each value of a TablePut with one more
	// byte at its end.
	defectWrongTableValue = "wrong_table_value"
	// defectWrongStreamEvent writes each event of a StreamAppend with one
	// more byte at its end.
	defectWrongStreamEvent = "wrong_stream_event"
)

// wrong returns b with one more byte at its end, in a new slice.
func wrong(b []byte) []byte { return append(append([]byte{}, b...), 0) }

// write writes the effects of e to the two layers. It writes the events
// first, and then the batch of the table changes, which carries record.
func (m *Machine) write(e Entry, record []byte) error {
	var b kv.Batch
	for _, eff := range e.Effects {
		switch eff := eff.(type) {
		case TablePut:
			value := eff.Value
			if testport.Enabled && testport.Defect(defectWrongTableValue) {
				value = wrong(value)
			}
			b.Set(eff.Key, value)
		case TableDelete:
			b.Delete(eff.Key)
		case StreamAppend:
			if len(eff.Events) > 0 {
				events := eff.Events
				if testport.Enabled && testport.Defect(defectWrongStreamEvent) {
					events = make([][]byte, len(eff.Events))
					for i, ev := range eff.Events {
						events[i] = wrong(ev)
					}
				}
				if err := m.streams.Append(uint64(eff.Stream), eff.Position, events); err != nil {
					return err
				}
			}
		}
	}
	b.SetApplied(record)
	return m.tables.Write(&b)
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
				n = m.streams.Len(uint64(eff.Stream))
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

// Close closes the two layers. It makes their writes durable first: it syncs
// the Stream layer, and then flushes the Table / State layer.
func (m *Machine) Close() error {
	return errors.Join(m.streams.Close(), m.tables.Close())
}
