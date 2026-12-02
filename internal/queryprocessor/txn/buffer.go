package txn

import (
	"slices"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
)

// buffer holds the writes of a transaction: for each key, the last value
// that the transaction put there, or its delete, and the ranges of the keys
// that the transaction deleted. The account of the transaction counts the
// last write at each key.
type buffer struct {
	acct   *account.Transaction
	writes map[string]write
	// ranges are the ranges that the transaction deleted, in the order of
	// the deletes.
	ranges []logentry.TableDeleteRange
}

// write is the last write of a transaction at one key.
type write struct {
	value   []byte
	deleted bool
}

// newBuffer returns an empty buffer whose writes acct counts.
func newBuffer(acct *account.Transaction) buffer {
	return buffer{acct: acct, writes: map[string]write{}}
}

// put records the write of value at key. The buffer keeps value. It fails
// when the account refuses the write, and then records nothing.
func (b *buffer) put(key, value []byte) error { return b.set(key, write{value: value}) }

// del records the delete of key. It fails as put does.
func (b *buffer) del(key []byte) error { return b.set(key, write{deleted: true}) }

// set makes w the last write at key, when the account counts it.
func (b *buffer) set(key []byte, w write) error {
	var err error
	if old, ok := b.writes[string(key)]; ok {
		err = b.acct.Replace(key, old.value, w.value)
	} else {
		err = b.acct.Write(key, w.value)
	}
	if err != nil {
		return err
	}
	b.writes[string(key)] = w
	return nil
}

// get returns the last write at key, and false when the transaction did not
// write key.
func (b *buffer) get(key []byte) (write, bool) {
	w, ok := b.writes[string(key)]
	return w, ok
}

// empty reports whether the transaction wrote nothing.
func (b *buffer) empty() bool { return len(b.writes) == 0 && len(b.ranges) == 0 }

// keys returns the keys from lower up to upper that the transaction wrote,
// in order. A nil upper is after every key.
func (b *buffer) keys(lower, upper []byte) []string {
	var keys []string
	for k := range b.writes {
		if k >= string(lower) && (upper == nil || k < string(upper)) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

// mutations returns the writes as the mutations of an entry: a
// TableDeleteRange for each range that the transaction deleted, in the order
// of the deletes, and then, in the order of keys, a TablePut for each value
// and a TableDelete for each delete. keys are keys that the transaction
// wrote. The ranges come first, so that they do not remove the keys that the
// transaction wrote after it deleted them.
//
// It also returns the point range of each key of keys, in the same order.
// The key of a mutation and its range share one copy of the key.
func (b *buffer) mutations(keys []string) ([]logentry.Mutation, []commitrequest.Range) {
	mutations := make([]logentry.Mutation, 0, len(b.ranges)+len(keys))
	for _, r := range b.ranges {
		mutations = append(mutations, r)
	}
	points := make([]commitrequest.Range, len(keys))
	for i, k := range keys {
		buf := make([]byte, len(k)+1)
		copy(buf, k)
		key := buf[:len(k):len(k)]
		points[i] = commitrequest.Range{Lower: key, Upper: buf}
		w := b.writes[k]
		if w.deleted {
			mutations = append(mutations, logentry.TableDelete{Key: key})
		} else {
			mutations = append(mutations, logentry.TablePut{Key: key, Value: w.value})
		}
	}
	return mutations, points
}
