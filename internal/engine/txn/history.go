package txn

import (
	"cmp"
	"slices"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// history is the history of the committed writes: for each entry that the
// leader appended for a transaction, its LSN, the keys that it wrote, and
// the objects that it dropped. A transaction conflicts when an entry after
// its snapshot wrote a key in a range that it read, or dropped a table that
// it used. The history keeps each key, and never merges keys into a range.
// It does not keep the ranges that an entry deleted: the entry of a drop
// also deletes the definition of the table, which the history keeps.
//
// The history drops the entries that no live snapshot is before. Only the
// holder of the token of serial uses it.
type history struct {
	// entries are in the order of their LSNs.
	entries []historyEntry
	// floor is the LSN up to which the history dropped the entries. The
	// history does not know the writes of an entry at floor or before it.
	floor statemachine.LSN
}

// historyEntry is the writes of one entry.
type historyEntry struct {
	lsn statemachine.LSN
	// keys are the keys that the entry wrote, in order.
	keys []string
	// dropped are the IDs of the objects whose definitions the entry
	// deleted.
	dropped []catalog.ObjectID
}

// add adds the entry at lsn, which wrote keys, in order, and deleted the
// definitions of the objects dropped. lsn is after the LSN of every entry of
// h.
func (h *history) add(lsn statemachine.LSN, keys []string, dropped []catalog.ObjectID) {
	h.entries = append(h.entries, historyEntry{lsn: lsn, keys: keys, dropped: dropped})
}

// droppedObjects returns the IDs of the objects whose definitions effects
// delete.
func droppedObjects(effects []statemachine.Effect) []catalog.ObjectID {
	var ids []catalog.ObjectID
	for _, e := range effects {
		d, ok := e.(statemachine.TableDelete)
		if !ok {
			continue
		}
		if kind, id := readObject(d.Key); kind == keys.Descriptor && id != 0 {
			ids = append(ids, catalog.ObjectID(id))
		}
	}
	return ids
}

// drop drops the entries at lsn and before it. A transaction whose snapshot
// is before lsn can no longer learn what those entries wrote.
func (h *history) drop(lsn statemachine.LSN) {
	if lsn <= h.floor {
		return
	}
	h.floor = lsn
	i, _ := slices.BinarySearchFunc(h.entries, lsn+1, func(e historyEntry, lsn statemachine.LSN) int {
		return cmp.Compare(e.lsn, lsn)
	})
	if i == 0 {
		return
	}
	n := copy(h.entries, h.entries[i:])
	clear(h.entries[n:])
	h.entries = h.entries[:n]
}

// conflicts reports whether an entry after snapshot wrote a key in a range
// of reads, or dropped a table of used. It also reports true when the
// history dropped an entry after snapshot, because it no longer knows what
// that entry wrote.
func (h *history) conflicts(snapshot statemachine.LSN, reads *readIndex, used map[catalog.ObjectID]struct{}) bool {
	if snapshot < h.floor {
		return true
	}
	i, _ := slices.BinarySearchFunc(h.entries, snapshot+1, func(e historyEntry, lsn statemachine.LSN) int {
		return cmp.Compare(e.lsn, lsn)
	})
	for _, e := range h.entries[i:] {
		if reads.overlaps(e.keys) || e.drops(used) {
			return true
		}
	}
	return false
}

// drops reports whether the entry dropped an object of used.
func (e historyEntry) drops(used map[catalog.ObjectID]struct{}) bool {
	return slices.ContainsFunc(e.dropped, func(id catalog.ObjectID) bool {
		_, ok := used[id]
		return ok
	})
}
