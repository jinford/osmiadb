package txn

import (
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
func (b *buffer) empty() bool { return len(b.writes) == 0 && len(b.deletes) == 0 }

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
	return nil
}
