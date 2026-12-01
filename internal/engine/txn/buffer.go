package txn

import (
	"slices"

	"github.com/osmiadb/osmia/internal/statemachine"
)

// buffer holds the writes of a transaction: for each key, the last value
// that the transaction put there, or its delete, and the ranges of the keys
// that the transaction deleted.
type buffer struct {
	writes map[string]write
	// ranges are the ranges that the transaction deleted, in the order of
	// the deletes.
	ranges []statemachine.TableDeleteRange
}

// write is the last write of a transaction at one key.
type write struct {
	value   []byte
	deleted bool
}

func newBuffer() buffer { return buffer{writes: map[string]write{}} }

// put records the write of value at key. The buffer keeps value.
func (b buffer) put(key, value []byte) { b.writes[string(key)] = write{value: value} }

// del records the delete of key.
func (b buffer) del(key []byte) { b.writes[string(key)] = write{deleted: true} }

// get returns the last write at key, and false when the transaction did not
// write key.
func (b buffer) get(key []byte) (write, bool) {
	w, ok := b.writes[string(key)]
	return w, ok
}

// empty reports whether the transaction wrote nothing.
func (b buffer) empty() bool { return len(b.writes) == 0 && len(b.ranges) == 0 }

// keys returns the keys from lower up to upper that the transaction wrote,
// in order. A nil upper is after every key.
func (b buffer) keys(lower, upper []byte) []string {
	var keys []string
	for k := range b.writes {
		if k >= string(lower) && (upper == nil || k < string(upper)) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

// effects returns the writes as the effects of an entry: a
// TableDeleteRange for each range that the transaction deleted, in the order
// of the deletes, and then, in the order of the keys, a TablePut for each
// value and a TableDelete for each delete. The ranges come first, so that
// they do not remove the keys that the transaction wrote after it deleted
// them.
func (b buffer) effects() []statemachine.Effect {
	keys := b.keys(nil, nil)
	effects := make([]statemachine.Effect, 0, len(b.ranges)+len(keys))
	for _, r := range b.ranges {
		effects = append(effects, r)
	}
	for _, k := range keys {
		w := b.writes[k]
		if w.deleted {
			effects = append(effects, statemachine.TableDelete{Key: []byte(k)})
		} else {
			effects = append(effects, statemachine.TablePut{Key: []byte(k), Value: w.value})
		}
	}
	return effects
}
