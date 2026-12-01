package txn

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// maxHistoryBytes is the limit of the size of the history, for the whole
// instance: the bytes of the keys of its entries, and of the IDs of the
// objects that they dropped.
const maxHistoryBytes = 128 << 20

// objectIDBytes is the size that the history counts for the ID of an object
// that an entry dropped: the bytes of the ID.
const objectIDBytes = 8

// errHistoryLimit is the failure of the commit of a transaction whose
// snapshot is before an entry that the history dropped at its limit. It is
// a conflict, so errors.Is reports errConflict for it too.
var errHistoryLimit = fmt.Errorf("%w: the history of the committed writes dropped an entry after the snapshot at its limit of %d bytes", errConflict, maxHistoryBytes)

// history is the history of the committed writes: for each entry that the
// leader appended for a transaction, its LSN, the keys that it wrote, and
// the objects that it dropped. A transaction conflicts when an entry after
// its snapshot wrote a key in a range that it read, or dropped a table that
// it used. The history keeps each key, and never merges keys into a range.
// It does not keep the ranges that an entry deleted: the entry of a drop
// also deletes the definition of the table, which the history keeps.
//
// The history drops the entries that no live snapshot is before. Then it
// drops its oldest entries while their keys and IDs have more bytes than its
// limit.
// Only the holder of the token of serial uses it.
type history struct {
	// entries are in the order of their LSNs.
	entries []historyEntry
	// floor is the LSN up to which the history dropped the entries. The
	// history does not know the writes of an entry at floor or before it.
	floor statemachine.LSN
	// limited is the LSN up to which the history dropped the entries to
	// keep its size within max.
	limited statemachine.LSN
	// size is the sum of the sizes of entries.
	size int64
	// max is the limit of size.
	max int64
}

// historyEntry is the writes of one entry.
type historyEntry struct {
	lsn statemachine.LSN
	// keys are the keys that the entry wrote, in order.
	keys []string
	// dropped are the IDs of the objects whose definitions the entry
	// deleted.
	dropped []catalog.ObjectID
	// size is the sum of the bytes of keys and of the IDs of dropped.
	size int64
}

// add adds the entry at lsn, which wrote keys, in order, and deleted the
// definitions of the objects dropped. lsn is after the LSN of every entry of
// h.
func (h *history) add(lsn statemachine.LSN, keys []string, dropped []catalog.ObjectID) {
	size := int64(len(dropped)) * objectIDBytes
	for _, k := range keys {
		size += int64(len(k))
	}
	h.entries = append(h.entries, historyEntry{lsn: lsn, keys: keys, dropped: dropped, size: size})
	h.size += size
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

// limit drops the oldest entries while the size of h is over its limit.
func (h *history) limit() {
	n := 0
	for h.size > h.max && n < len(h.entries) {
		h.size -= h.entries[n].size
		n++
	}
	if n == 0 {
		return
	}
	h.limited = h.entries[n-1].lsn
	h.floor = max(h.floor, h.limited)
	h.cut(n)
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
	for _, e := range h.entries[:i] {
		h.size -= e.size
	}
	h.cut(i)
}

// cut removes the first n entries.
func (h *history) cut(n int) {
	if n == 0 {
		return
	}
	m := copy(h.entries, h.entries[n:])
	clear(h.entries[m:])
	h.entries = h.entries[:m]
}

// conflicts returns nil when no entry after snapshot wrote a key in a range
// of reads, or dropped a table of used. Otherwise it returns errConflict, or
// errHistoryLimit when the history dropped an entry after snapshot at its
// limit: it no longer knows what that entry wrote.
func (h *history) conflicts(snapshot statemachine.LSN, reads *readIndex, used map[catalog.ObjectID]struct{}) error {
	if snapshot < h.limited {
		return errHistoryLimit
	}
	if snapshot < h.floor {
		return errConflict
	}
	i, _ := slices.BinarySearchFunc(h.entries, snapshot+1, func(e historyEntry, lsn statemachine.LSN) int {
		return cmp.Compare(e.lsn, lsn)
	})
	for _, e := range h.entries[i:] {
		if reads.overlaps(e.keys) || e.drops(used) {
			return errConflict
		}
	}
	return nil
}

// drops reports whether the entry dropped an object of used.
func (e historyEntry) drops(used map[catalog.ObjectID]struct{}) bool {
	return slices.ContainsFunc(e.dropped, func(id catalog.ObjectID) bool {
		_, ok := used[id]
		return ok
	})
}
