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
//
// A Machine that Open opens keeps a checkpoint in its directory: the LSN up
// to which both layers are durable. Open starts the state again at the last
// checkpoint, and the Log Layer then passes the entries after it. Snapshot
// writes all the state at one LSN, and Restore replaces the state with it.
//
// The goroutines that run transactions and queries read the state through
// the Views of a Machine, while the Log Layer applies entries. A View reads
// the Table / State layer at the LSN of one entry.
package statemachine

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/gen/internalv1"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/stream"
	"github.com/osmiadb/osmia/internal/testport"
	"github.com/osmiadb/osmia/internal/types/keyspace"
	"github.com/osmiadb/osmia/internal/vfs"
)

// Snapshot is the state at one LSN. The State Machine writes it. The Log
// Layer keeps it, and passes it to a State Machine that starts before its
// LSN.
//
// The Data that Machine.Snapshot writes is the encoding of one entry that
// builds the state from the empty state: the leader time of the state, a
// TablePut for each key of the Table / State layer in the order of the keys,
// and then a StreamAppend at position 0 with all the events of each stream,
// in the order of the streams. So a snapshot has the forward compatible
// encoding of an entry: a build skips the fields that it does not know, and
// refuses a kind of effect that it does not know.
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
// Log Layer calls it from one goroutine. Other goroutines read the state
// through Views.
type Machine struct {
	tables     *kv.EngineStore
	streams    *stream.Store
	applied    LSN
	leaderTime time.Time
	// views gives the state to other goroutines.
	views *Views
	// written is the LSN of the last entry whose writes the Table / State
	// layer can hold. It is after applied while the Machine applies again
	// the entries that the layer held when the Machine started. The state is
	// then not the state at one LSN.
	written LSN
	// fsys and dir hold the checkpoint file of a Machine that Open opened.
	// dir is "" for a Machine that New returned.
	fsys vfs.FS
	dir  string
	// failed holds the error of a write to a layer that failed. The layers
	// can then hold a part of an entry, so the Machine applies no more
	// entries.
	failed error
	closed bool
}

// The directories of the two layers, in the directory that Open gets.
const (
	tablesDir  = "kv"
	streamsDir = "streams"
)

// Options are the options of Open.
type Options struct {
	// OnBroken is the function that the Table / State layer calls when it
	// breaks, with the error that broke it. The layer writes its data to the
	// disk in its own goroutine, so it can break while no method of the
	// Machine runs. That goroutine calls OnBroken, once, with no lock of the
	// layer held. The Machine does not call it. Each later method of the
	// Machine that uses the layer returns the error, also an Apply or a
	// Restore that waits in a write to the layer when the layer breaks. A
	// server passes a function that stops the process.
	//
	// OnBroken must not call the Machine. The layer does not call it for a
	// failure while the layer opens: Open returns that error. OnBroken can
	// be nil.
	OnBroken func(err error)
	// Clock is the clock of the Table / State layer: the time of its storage
	// engine, and the timers on which its goroutine waits. The Machine does
	// not read it. It must not be nil.
	Clock clock.Clock
}

// Open opens the Machine in the directory dir on fsys, and starts its state
// at the last checkpoint. It makes the directory and an empty state when dir
// holds no Machine.
//
// Open cuts each segment of the Stream layer back to its size at the
// checkpoint, and removes the segments and the streams that the checkpoint
// does not have. The Table / State layer can hold the writes of entries
// after the checkpoint, as New says. The Log Layer then passes the entries
// after the checkpoint. The leader time of the entry at the checkpoint is the
// leader time that the next entry must not go back from.
//
// Open fails, with ErrDataCorrupted in the chain, when the disk does not hold
// what the last checkpoint made durable: the checkpoint file is missing next
// to the layers or fails its checksum, a segment is missing or is shorter
// than its size at the checkpoint, or the applied record of the Table / State
// layer names an entry before the checkpoint.
func Open(fsys vfs.FS, dir string, o Options) (*Machine, error) {
	m, err := open(fsys, dir, o)
	if err != nil {
		return nil, fmt.Errorf("open the state machine in %s: %w", dir, err)
	}
	return m, nil
}

func open(fsys vfs.FS, dir string, o Options) (*Machine, error) {
	if err := makeDir(fsys, dir); err != nil {
		return nil, err
	}
	cp, err := startCheckpoint(fsys, dir)
	if err != nil {
		return nil, err
	}
	if err := stream.Cut(fsys, filepath.Join(dir, streamsDir), cp.segments); err != nil {
		return nil, err
	}
	tables, err := kv.Open(fsys, filepath.Join(dir, tablesDir), kv.Options{OnBroken: o.OnBroken, Clock: o.Clock, Group: keyspace.Group})
	if err != nil {
		return nil, err
	}
	streams, err := stream.Open(fsys, filepath.Join(dir, streamsDir), stream.Options{})
	if err != nil {
		return nil, errors.Join(err, tables.Close())
	}
	m, err := New(tables, streams, Start{LSN: cp.lsn, LeaderTime: cp.leaderTime})
	if err != nil {
		return nil, errors.Join(err, streams.Close(), tables.Close())
	}
	m.fsys, m.dir = fsys, dir
	return m, nil
}

// startCheckpoint returns the last checkpoint in dir. A directory with no
// layers and no checkpoint file gets the checkpoint of the empty state before
// the layers exist. So a missing checkpoint file next to the layers means
// that the disk lost it.
func startCheckpoint(fsys vfs.FS, dir string) (checkpoint, error) {
	if err := fsys.Remove(filepath.Join(dir, checkpointName+tmpSuffix)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return checkpoint{}, diskerr.WriteFailed(fmt.Errorf("remove the checkpoint file that a failed checkpoint left: %w", err))
	}
	cp, found, err := readCheckpoint(fsys, dir)
	if err != nil || found {
		return cp, err
	}
	for _, layer := range []string{tablesDir, streamsDir} {
		switch _, err := fsys.Stat(filepath.Join(dir, layer)); {
		case err == nil:
			return checkpoint{}, diskerr.Corrupted(fmt.Errorf("the directory has the layer %s and no checkpoint file", layer))
		case !errors.Is(err, fs.ErrNotExist):
			return checkpoint{}, diskerr.Corrupted(err)
		}
	}
	return checkpoint{}, writeCheckpoint(fsys, dir, checkpoint{})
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
// New fails, with ErrDataCorrupted in the chain, when the applied record of
// the Table / State layer names an entry before at.LSN, because the layer
// then lost writes, or when the record is not valid.
//
// A Machine that New returns has no directory, so it keeps no checkpoint
// file: Checkpoint only makes the layers durable.
func New(tables *kv.EngineStore, streams *stream.Store, at Start) (*Machine, error) {
	record, err := tables.Applied()
	if err != nil {
		return nil, fmt.Errorf("start the state machine at LSN %d: %w", at.LSN, err)
	}
	written, err := recordLSN(record)
	if err != nil {
		return nil, fmt.Errorf("start the state machine at LSN %d: %w", at.LSN, err)
	}
	if written < at.LSN {
		return nil, diskerr.Corrupted(fmt.Errorf("start the state machine at LSN %d: the table / state layer has the writes of the entries up to LSN %d, so it lost writes", at.LSN, written))
	}
	return &Machine{tables: tables, streams: streams, applied: at.LSN, leaderTime: at.LeaderTime, views: newViews(tables, at, written), written: written}, nil
}

// Layers returns the two layers of m, so that a check can read them without
// the Machine, and the server can read the numbers of the metrics of the
// Table / State layer. The caller must not write to them or close them.
func (m *Machine) Layers() (*kv.EngineStore, *stream.Store) { return m.tables, m.streams }

// Views returns the Views of m, through which other goroutines read the
// state while m applies entries.
func (m *Machine) Views() *Views { return m.views }

// AppliedLSN returns the LSN of the last entry that the Machine applied, or
// 0 before the first entry.
func (m *Machine) AppliedLSN() LSN { return m.applied }

// LeaderTime returns the leader time of the last entry that the Machine
// applied, or the zero time before the first entry.
func (m *Machine) LeaderTime() time.Time { return m.leaderTime }

// Apply applies the committed entry at lsn, which EncodeEntry encoded in
// data. lsn must follow the LSN of the last entry that the Machine applied.
// Apply writes the table changes of the entry to the Table / State layer as
// one batch, with an applied record, and the events to the Stream layer. The
// record names lsn, or the last entry whose writes the layer held when the
// Machine started, when that entry is after lsn. So the record never goes
// back, and a later start knows that the layer can hold those writes. When
// the record names lsn, Apply then publishes lsn to the Views.
//
// Apply fails, and leaves the state as it is, when lsn does not follow, when
// data is not an entry that this build can apply, when the leader time goes
// back, when a TableDeleteRange does not have Lower before Upper, or when a
// StreamAppend does not start at the end of its stream. Each
// of these is a defect in the leader or in the Log Layer, or data that the
// disk did not keep.
//
// Apply also fails when a write to a layer fails. Then the layers can hold a
// part of the entry, so the Machine refuses every later entry. A Machine
// that starts again from a point before the entry builds the state again.
//
// The Table / State layer makes a write wait while it has too much data to
// flush. When the layer breaks during that wait, Apply returns the error
// that broke it, and the layer calls OnBroken of the Options.
func (m *Machine) Apply(lsn LSN, data []byte) error {
	if m.failed != nil {
		return fmt.Errorf("apply the entry at LSN %d: %w", lsn, m.stopped())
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
	written := max(lsn, m.written)
	record, err := appliedRecord(written)
	if err != nil {
		return fmt.Errorf("apply the entry at LSN %d: %w", lsn, err)
	}
	if err := m.write(e, record); err != nil {
		m.fail(fmt.Errorf("write the entry at LSN %d: %w", lsn, err))
		return fmt.Errorf("apply the entry at LSN %d: %w", lsn, err)
	}
	m.applied = lsn
	m.leaderTime = e.LeaderTime
	m.written = written
	if lsn == written {
		m.views.publish(lsn, e.LeaderTime)
	}
	return nil
}

// fail stops m after err, a failed write. The layers can then hold a part of
// an entry, so m applies no more entries, and Views gives no more Views.
func (m *Machine) fail(err error) {
	m.failed = err
	m.views.stop(m.stopped())
}

// appliedRecord returns the applied record that names lsn.
func appliedRecord(lsn LSN) ([]byte, error) {
	record, err := proto.MarshalOptions{Deterministic: true}.Marshal(&internalv1.AppliedRecord{Lsn: uint64(lsn)})
	if err != nil {
		return nil, fmt.Errorf("encode the applied record: %w", err)
	}
	return record, nil
}

// stopped returns the error of a Machine that stopped after a failed write.
func (m *Machine) stopped() error {
	return fmt.Errorf("the state machine stopped after a failed write: %w", m.failed)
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
	// defectEventsWithoutTableChanges writes only the events of an entry
	// that has an event, and drops the table changes of the entry.
	defectEventsWithoutTableChanges = "events_without_table_changes"
)

// wrong returns b with one more byte at its end, in a new slice.
func wrong(b []byte) []byte { return append(append([]byte{}, b...), 0) }

// write writes the effects of e to the two layers. It writes the events
// first, and then the batch of the table changes, which carries record.
func (m *Machine) write(e Entry, record []byte) error {
	dropTables := testport.Enabled && testport.Defect(defectEventsWithoutTableChanges) && hasEvent(e)
	var b kv.Batch
	for _, eff := range e.Effects {
		switch eff := eff.(type) {
		case TablePut:
			if dropTables {
				continue
			}
			value := eff.Value
			if testport.Enabled && testport.Defect(defectWrongTableValue) {
				value = wrong(value)
			}
			b.Set(eff.Key, value)
		case TableDelete:
			if dropTables {
				continue
			}
			b.Delete(eff.Key)
		case TableDeleteRange:
			if dropTables {
				continue
			}
			b.DeleteRange(eff.Lower, eff.Upper)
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

// hasEvent reports whether e appends an event to a stream.
func hasEvent(e Entry) bool {
	for _, eff := range e.Effects {
		if a, ok := eff.(StreamAppend); ok && len(a.Events) > 0 {
			return true
		}
	}
	return false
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
		case TableDeleteRange:
			if err := checkRange(i, len(e.Effects), eff); err != nil {
				return err
			}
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

// Checkpoint makes the state durable at the LSN of the last entry that the
// Machine applied. It syncs the Stream layer, then flushes the Table / State
// layer, and then replaces the checkpoint file with the LSN, the leader time
// of the entry at the LSN, and the size of each segment. Open starts again at
// the last checkpoint. The Log Layer can drop the entries up to the LSN of a
// checkpoint, and no others.
//
// When Checkpoint fails, the Machine stops, as after a failed Apply. A sync
// that failed cannot be tried again, because the disk can have dropped the
// data that the sync did not make durable.
func (m *Machine) Checkpoint() error {
	if m.failed != nil {
		return fmt.Errorf("make a checkpoint at LSN %d: %w", m.applied, m.stopped())
	}
	if err := m.checkpoint(); err != nil {
		m.fail(fmt.Errorf("make a checkpoint at LSN %d: %w", m.applied, err))
		return m.failed
	}
	return nil
}

// checkpoint makes the checkpoint at the LSN of the state.
func (m *Machine) checkpoint() error {
	if err := m.streams.Sync(); err != nil {
		return err
	}
	if err := m.tables.Flush(); err != nil {
		return err
	}
	if m.dir == "" {
		return nil
	}
	if err := writeCheckpoint(m.fsys, m.dir, checkpoint{lsn: m.applied, leaderTime: m.leaderTime, segments: m.streams.Segments()}); err != nil {
		return err
	}
	testport.Scene(sceneCheckpointWritten)
	return nil
}

// sceneCheckpointWritten is the scene of a checkpoint file that a Machine
// made durable.
const sceneCheckpointWritten = "checkpoint_written"

// Replaying reports whether the Machine applies again the entries that the
// Table / State layer held when the Machine started. The layer then holds
// writes of entries after the LSN of the state, so the state is not the
// state at one LSN, and Snapshot fails.
func (m *Machine) Replaying() bool { return m.applied < m.written }

// Snapshot makes a checkpoint, as Checkpoint does, and returns the snapshot
// of all the state at its LSN. The caller passes it to Log.SaveSnapshot, so
// that the Log Layer drops only the entries up to the checkpoint.
//
// Snapshot fails, and changes nothing, while the Machine applies again the
// entries that the Table / State layer held when the Machine started
// (Replaying). It succeeds again after the Machine applied those entries.
func (m *Machine) Snapshot() (Snapshot, error) {
	if m.failed != nil {
		return Snapshot{}, fmt.Errorf("write a snapshot at LSN %d: %w", m.applied, m.stopped())
	}
	if m.Replaying() {
		return Snapshot{}, fmt.Errorf("write a snapshot at LSN %d: the table / state layer can hold the writes of the entries up to LSN %d, so the state is not the state at one LSN until the state machine applies them", m.applied, m.written)
	}
	if err := m.Checkpoint(); err != nil {
		return Snapshot{}, fmt.Errorf("write a snapshot: %w", err)
	}
	data, err := m.encodeState()
	if err != nil {
		return Snapshot{}, fmt.Errorf("write a snapshot at LSN %d: %w", m.applied, err)
	}
	return Snapshot{LSN: m.applied, Data: data}, nil
}

// encodeState returns the data of a snapshot of the state.
func (m *Machine) encodeState() ([]byte, error) {
	e := Entry{LeaderTime: m.leaderTime}
	if err := m.tables.Scan(nil, nil, func(key, value []byte) error {
		e.Effects = append(e.Effects, TablePut{Key: bytes.Clone(key), Value: bytes.Clone(value)})
		return nil
	}); err != nil {
		return nil, err
	}
	for _, id := range m.streams.Streams() {
		a := StreamAppend{Stream: StreamID(id)}
		if err := m.streams.Scan(id, func(event []byte) error {
			a.Events = append(a.Events, bytes.Clone(event))
			return nil
		}); err != nil {
			return nil, err
		}
		e.Effects = append(e.Effects, a)
	}
	return EncodeEntry(e)
}

// Restore replaces the state with the state of the snapshot s, which
// Snapshot wrote. It fails, and leaves the state as it is, when s.Data is not
// the data of a snapshot that this build can restore.
//
// Restore first makes the checkpoint of the empty state, then replaces the
// two layers, and then makes the checkpoint at s.LSN. So after a crash in
// between, Open starts at the empty state, and the Log Layer passes the
// snapshot again. When a write fails, the Machine stops, as after a failed
// Apply. When the Table / State layer breaks while it makes the write of
// Restore wait, Restore returns the error that broke it, as an Apply.
func (m *Machine) Restore(s Snapshot) error {
	if m.failed != nil {
		return fmt.Errorf("restore the snapshot at LSN %d: %w", s.LSN, m.stopped())
	}
	e, err := decodeSnapshot(s)
	if err != nil {
		return fmt.Errorf("restore the snapshot at LSN %d: %w", s.LSN, err)
	}
	if err := m.restore(s.LSN, e); err != nil {
		m.fail(fmt.Errorf("restore the snapshot at LSN %d: %w", s.LSN, err))
		return m.failed
	}
	return nil
}

// restore replaces the two layers with the state of e at lsn.
func (m *Machine) restore(lsn LSN, e Entry) error {
	if m.dir != "" {
		if err := writeCheckpoint(m.fsys, m.dir, checkpoint{}); err != nil {
			return err
		}
	}
	for _, id := range m.streams.Streams() {
		if err := m.streams.Truncate(id, 0); err != nil {
			return err
		}
	}
	record, err := appliedRecord(lsn)
	if err != nil {
		return err
	}
	var b kv.Batch
	b.DeleteRange(nil, nil)
	for _, eff := range e.Effects {
		switch eff := eff.(type) {
		case TablePut:
			b.Set(eff.Key, eff.Value)
		case StreamAppend:
			if err := m.streams.Append(uint64(eff.Stream), 0, eff.Events); err != nil {
				return err
			}
		}
	}
	b.SetApplied(record)
	if err := m.tables.Write(&b); err != nil {
		return err
	}
	m.applied, m.leaderTime, m.written = lsn, e.LeaderTime, lsn
	m.views.publish(lsn, e.LeaderTime)
	return m.checkpoint()
}

// decodeSnapshot decodes the data of s, and checks that it has the shape
// that Snapshot writes: TablePut effects in the order of their keys, each key
// once, and StreamAppend effects at position 0 with at least one event, in
// the order of their streams, each stream once.
func decodeSnapshot(s Snapshot) (Entry, error) {
	e, err := DecodeEntry(s.LSN, s.Data)
	if err != nil {
		return Entry{}, err
	}
	var lastKey []byte
	var lastStream StreamID
	puts, appends := 0, 0
	for i, eff := range e.Effects {
		switch eff := eff.(type) {
		case TablePut:
			if puts > 0 && bytes.Compare(eff.Key, lastKey) <= 0 {
				return Entry{}, fmt.Errorf("effect %d of %d of the snapshot puts a key that is not after the key before it", i, len(e.Effects))
			}
			lastKey = eff.Key
			puts++
		case StreamAppend:
			switch {
			case eff.Position != 0:
				return Entry{}, fmt.Errorf("effect %d of %d of the snapshot appends to stream %d at position %d, and a snapshot appends at position 0", i, len(e.Effects), eff.Stream, eff.Position)
			case len(eff.Events) == 0:
				return Entry{}, fmt.Errorf("effect %d of %d of the snapshot appends no event to stream %d", i, len(e.Effects), eff.Stream)
			case appends > 0 && eff.Stream <= lastStream:
				return Entry{}, fmt.Errorf("effect %d of %d of the snapshot appends to stream %d, which is not after the stream %d before it", i, len(e.Effects), eff.Stream, lastStream)
			}
			lastStream = eff.Stream
			appends++
		default:
			return Entry{}, fmt.Errorf("effect %d of %d of the snapshot has the type %T, and a snapshot has only TablePut and StreamAppend effects", i, len(e.Effects), eff)
		}
	}
	return e, nil
}

// Close makes a checkpoint, as Checkpoint does, and closes the two layers.
// After a failed write, it only closes the layers, and returns the error of
// the write. Views gives no View after Close, and each View that is open
// then fails, because its layer closed.
func (m *Machine) Close() error {
	var err error
	switch {
	case m.closed:
	case m.failed != nil:
		err = m.stopped()
	default:
		err = m.Checkpoint()
	}
	m.closed = true
	m.views.stop(ErrClosed)
	return errors.Join(err, m.streams.Close(), m.tables.Close())
}
