package txn

import (
	"maps"
	"slices"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
)

// buffer holds the writes of a transaction: for each key, the last value
// that the transaction put there, or its delete, and the ranges of the keys
// that the transaction deleted. A write of a row keeps the table of the row
// too, and a delete of ranges that depend on the catalog keeps what builds
// them. The account of the transaction counts the last write at each key.
type buffer struct {
	acct   *account.Transaction
	writes map[string]write
	// order holds the keys of writes in order, so that a scan finds the
	// writes of its range without a walk of every write.
	order keyOrder
	// deletes are the deletes of ranges of the transaction, in their
	// order.
	deletes []deletion
}

// write is the last write of a transaction at one key.
type write struct {
	value   []byte
	deleted bool
	// rows is the table of the row whose key, and value for a put, the
	// write holds. It is nil for a key that is not the key of a row, such
	// as a key of the catalog.
	rows Rows
}

// newBuffer returns an empty buffer whose writes acct counts.
func newBuffer(acct *account.Transaction) buffer {
	return buffer{acct: acct, writes: map[string]write{}}
}

// put records the write of value at key, which encode a row of rows, or of
// no table when rows is nil. The buffer keeps value and rows. It fails when
// the account refuses the write, and then records nothing.
func (b *buffer) put(key, value []byte, rows Rows) error {
	return b.set(key, write{value: value, rows: rows})
}

// del records the delete of key, the key of a row of rows, or of no table
// when rows is nil. It fails as put does.
func (b *buffer) del(key []byte, rows Rows) error {
	return b.set(key, write{deleted: true, rows: rows})
}

// set makes w the last write at key, when the account counts it.
func (b *buffer) set(key []byte, w write) error {
	old, ok := b.writes[string(key)]
	var err error
	if ok {
		err = b.acct.Replace(key, old.value, w.value)
	} else {
		err = b.acct.Write(key, w.value)
	}
	if err != nil {
		return err
	}
	if !ok {
		b.order.add(string(key))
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
func (b *buffer) empty() bool { return len(b.writes) == 0 && len(b.deletes) == 0 }

// keys returns the keys from lower up to upper that the transaction wrote,
// in order. A nil upper is after every key. The caller owns the slice: later
// writes do not change it.
func (b *buffer) keys(lower, upper []byte) []string {
	return b.order.span(string(lower), upper)
}

// mutations returns the writes as the mutations of an entry: a
// TableDeleteRange for each range that the transaction deleted, in the order
// of the deletes, and then, in the order of keys, a TablePut for each value
// and a TableDelete for each delete. keys are keys that the transaction
// wrote. The ranges come first, so that they do not remove the keys that the
// transaction wrote after it deleted them.
//
// It also returns the ranges that the transaction wrote, in the same order:
// each range that it deleted, and the point range of each key of keys. The
// key of a mutation and its range share one copy of the key.
func (b *buffer) mutations(keys []string) ([]logentry.Mutation, []commitrequest.Range) {
	n := len(keys)
	for _, d := range b.deletes {
		n += len(d.ranges)
	}
	mutations := make([]logentry.Mutation, 0, n)
	written := make([]commitrequest.Range, 0, n)
	for _, d := range b.deletes {
		for _, r := range d.ranges {
			mutations = append(mutations, r)
			written = append(written, commitrequest.Range{Lower: r.Lower, Upper: r.Upper})
		}
	}
	for _, k := range keys {
		buf := make([]byte, len(k)+1)
		copy(buf, k)
		key := buf[:len(k):len(k)]
		written = append(written, commitrequest.Range{Lower: key, Upper: buf})
		w := b.writes[k]
		if w.deleted {
			mutations = append(mutations, logentry.TableDelete{Key: key})
		} else {
			mutations = append(mutations, logentry.TablePut{Key: key, Value: w.value})
		}
	}
	return mutations, written
}

// buildAgain builds the key of each write of a row again through the table
// of the row, with the catalog c, and for a put its value too. The new
// writes take the place of the old ones, in the order of the old keys, and
// the account counts them in place of the old ones. The writes of the other
// keys stay. buildAgain fails at the first row that does not build, or whose
// write the account refuses. The buffer then keeps the old writes, which the
// account no longer counts, and the transaction must not commit.
func (b *buffer) buildAgain(c catalog.Reader) error {
	writes := make(map[string]write, len(b.writes))
	for _, k := range b.keys(nil, nil) {
		w := b.writes[k]
		if w.rows == nil {
			writes[k] = w
			continue
		}
		var key, value []byte
		var err error
		if w.deleted {
			key, err = w.rows.BuildDelete(c, []byte(k))
		} else {
			key, value, err = w.rows.BuildPut(c, []byte(k), w.value)
		}
		if err != nil {
			return err
		}
		b.acct.Unwrite([]byte(k), w.value)
		if err := b.acct.Write(key, value); err != nil {
			return err
		}
		writes[string(key)] = write{value: value, deleted: w.deleted, rows: w.rows}
	}
	b.writes = writes
	b.order = keyOrder{base: slices.Sorted(maps.Keys(writes))}
	return nil
}

// keyOrder is a set of keys in order. It keeps them in two sorted slices: a
// new key goes into recent, and recent merges into base when it holds more
// keys than the square root of the keys of base. An add then moves O(√n)
// keys, amortized, where a single sorted slice moves O(n), and a range is
// two binary searches and the keys in it.
type keyOrder struct {
	base, recent []string
}

// minRecent is the size that recent reaches before it merges into base,
// whatever the size of base.
const minRecent = 64

// add adds k, which the set does not hold.
func (o *keyOrder) add(k string) {
	i, _ := slices.BinarySearch(o.recent, k)
	o.recent = slices.Insert(o.recent, i, k)
	if n := len(o.recent); n > minRecent && n*n > len(o.base) {
		o.merge()
	}
}

// merge moves the keys of recent into base, from the end of both, so that
// base keeps its order and its array when it has room.
func (o *keyOrder) merge() {
	i, j := len(o.base)-1, len(o.recent)-1
	o.base = slices.Grow(o.base, len(o.recent))[:len(o.base)+len(o.recent)]
	for k := len(o.base) - 1; j >= 0; k-- {
		if i >= 0 && o.base[i] > o.recent[j] {
			o.base[k] = o.base[i]
			i--
		} else {
			o.base[k] = o.recent[j]
			j--
		}
	}
	clear(o.recent)
	o.recent = o.recent[:0]
}

// bounds returns the indexes of keys, which are in order, from lower up to
// upper: keys[i:j]. A nil upper is after every key.
func bounds(keys []string, lower string, upper []byte) (i, j int) {
	i, _ = slices.BinarySearch(keys, lower)
	j = len(keys)
	if upper != nil {
		j, _ = slices.BinarySearch(keys, string(upper))
	}
	return i, max(i, j)
}

// span returns a new slice of the keys from lower up to upper, in order. A
// nil upper is after every key.
func (o *keyOrder) span(lower string, upper []byte) []string {
	i, j := bounds(o.base, lower, upper)
	a := o.base[i:j]
	i, j = bounds(o.recent, lower, upper)
	b := o.recent[i:j]
	if len(a)+len(b) == 0 {
		return nil
	}
	keys := make([]string, 0, len(a)+len(b))
	for len(a) > 0 && len(b) > 0 {
		if a[0] < b[0] {
			keys, a = append(keys, a[0]), a[1:]
		} else {
			keys, b = append(keys, b[0]), b[1:]
		}
	}
	keys = append(keys, a...)
	return append(keys, b...)
}

// remove removes the keys from lower up to upper.
func (o *keyOrder) remove(lower string, upper []byte) {
	i, j := bounds(o.base, lower, upper)
	o.base = slices.Delete(o.base, i, j)
	i, j = bounds(o.recent, lower, upper)
	o.recent = slices.Delete(o.recent, i, j)
}
