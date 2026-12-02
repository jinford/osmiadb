package harness

import (
	bin "encoding/binary"
	"fmt"
	"maps"
	"slices"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/stream"
	"github.com/osmiadb/osmia/internal/types/keyenc"
)

// Model is the content of the Table / State layer and of the Stream layer,
// in a form that needs no State Machine.
type Model struct {
	// Tables maps each key of the Table / State layer to its value.
	Tables map[string]string `json:"tables"`
	// Streams holds the events of each stream that has at least one event,
	// in the order of their positions.
	Streams map[logentry.StreamID][]string `json:"streams"`
}

// StreamEndKey returns the key of the kind stream_end of the stream id: its
// tag, and the stream ID.
func StreamEndKey(id logentry.StreamID) string {
	return string(keyenc.AppendUint(keys.StreamEnd.Tag(), uint64(id)))
}

// StreamEndValue returns the value of a key of the kind stream_end for the
// end n of a stream: n as 8 bytes, big endian.
func StreamEndValue(n int) string { return string(bin.BigEndian.AppendUint64(nil, uint64(n))) }

// ReadLayers reads every key and value of tables and every event of
// streams.
func ReadLayers(tables kv.Store, streams *stream.Store) (Model, error) {
	m := Model{Tables: map[string]string{}, Streams: map[logentry.StreamID][]string{}}
	if err := tables.Scan(nil, nil, func(key, value []byte) error {
		m.Tables[string(key)] = string(value)
		return nil
	}); err != nil {
		return Model{}, fmt.Errorf("read the table / state layer: %w", err)
	}
	for _, id := range streams.Streams() {
		var events []string
		if err := streams.Scan(id, func(event []byte) error {
			events = append(events, string(event))
			return nil
		}); err != nil {
			return Model{}, fmt.Errorf("read stream %d of the stream layer: %w", id, err)
		}
		m.Streams[logentry.StreamID(id)] = events
	}
	return m, nil
}

// ModelOf applies the committed entries up to lsn to an empty Model, in the
// commit order, without a State Machine. A TablePut sets the value of its
// key, a TableDelete removes its key, a TableDeleteRange removes each key
// from its Lower up to its Upper, and a StreamAppend adds its events to the
// end of its stream. An entry that appends events to a stream also sets the
// key of the kind stream_end of the stream to its end, after its other
// mutations. ModelOf fails when the commits do not reach lsn,
// when a commit is not an entry, and when a StreamAppend does not start at
// the end of its stream.
func ModelOf(commits []Commit, lsn logentry.LSN) (Model, error) {
	m := Model{Tables: map[string]string{}, Streams: map[logentry.StreamID][]string{}}
	var last logentry.LSN
	for _, c := range commits {
		if c.LSN > lsn {
			break
		}
		e, err := logentry.DecodeEntry(c.LSN, c.Data)
		if err != nil {
			return Model{}, err
		}
		ends := map[logentry.StreamID]bool{}
		for i, eff := range e.Mutations {
			switch eff := eff.(type) {
			case logentry.TablePut:
				m.Tables[string(eff.Key)] = string(eff.Value)
			case logentry.TableDelete:
				delete(m.Tables, string(eff.Key))
			case logentry.TableDeleteRange:
				for k := range m.Tables {
					if k >= string(eff.Lower) && k < string(eff.Upper) {
						delete(m.Tables, k)
					}
				}
			case logentry.StreamAppend:
				if n := uint64(len(m.Streams[eff.Stream])); eff.Position != n {
					return Model{}, fmt.Errorf("mutation %d of %d of the entry at LSN %d appends to stream %d at position %d, and the stream has %d events", i, len(e.Mutations), c.LSN, eff.Stream, eff.Position, n)
				}
				for _, ev := range eff.Events {
					m.Streams[eff.Stream] = append(m.Streams[eff.Stream], string(ev))
				}
				if len(eff.Events) > 0 {
					ends[eff.Stream] = true
				}
			default:
				return Model{}, fmt.Errorf("mutation %d of %d of the entry at LSN %d has the type %T, which the model cannot apply", i, len(e.Mutations), c.LSN, eff)
			}
		}
		for id := range ends {
			m.Tables[StreamEndKey(id)] = StreamEndValue(len(m.Streams[id]))
		}
		last = c.LSN
	}
	if last != lsn {
		return Model{}, fmt.Errorf("the committed entries reach LSN %d, and the state is at LSN %d", last, lsn)
	}
	return m, nil
}

// CheckModel checks TX-2 at the unit of an entry, without a State Machine.
// commits are the committed entries in LSN order. state is the state of the
// State Machine of the run, and layers is the content of its two layers.
// The layers must hold exactly what ModelOf builds from the commits up to the
// LSN of state.
//
// CheckHistory and CheckReplay build their states through the same State
// Machine as the run, so they do not see a defect that every State Machine
// repeats. CheckModel sees it.
//
// The messages name the keys and the streams, and not the values or the
// events.
func CheckModel(commits []Commit, state State, layers Model) []Violation {
	var vs []Violation
	add := func(format string, args ...any) {
		vs = append(vs, Violation{Check: CheckNameHistory, Invariant: "TX-2", Message: fmt.Sprintf(format, args...)})
	}
	want, err := ModelOf(commits, state.LSN)
	if err != nil {
		add("the committed entries up to LSN %d build no model to compare with the layers: %v", state.LSN, err)
		return vs
	}
	keys := slices.Sorted(maps.Keys(want.Tables))
	for k := range layers.Tables {
		if _, ok := want.Tables[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		w, inModel := want.Tables[k]
		g, inLayer := layers.Tables[k]
		switch {
		case !inLayer:
			add("the table / state layer has no value at key %q, and the committed entries up to LSN %d put one there", k, state.LSN)
		case !inModel:
			add("the table / state layer has a value at key %q, and the committed entries up to LSN %d leave no value there", k, state.LSN)
		case g != w:
			add("the table / state layer has a value of %d bytes at key %q, which is not the value of %d bytes that the committed entries up to LSN %d put there", len(g), k, len(w), state.LSN)
		}
	}
	ids := slices.Sorted(maps.Keys(want.Streams))
	for id := range layers.Streams {
		if _, ok := want.Streams[id]; !ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		w, g := want.Streams[id], layers.Streams[id]
		if len(g) != len(w) {
			add("stream %d of the stream layer has %d events, and the committed entries up to LSN %d append %d events to it", id, len(g), state.LSN, len(w))
			continue
		}
		for i := range w {
			if g[i] != w[i] {
				add("the event at position %d of stream %d of the stream layer is not the event that the committed entries up to LSN %d append there", i, id, state.LSN)
				break
			}
		}
	}
	return vs
}
