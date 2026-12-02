package memtable

import (
	"bytes"
	"math"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// Iter walks the keys of a range of a memtable at a number. It is a
// base.Iterator. It never fails.
type Iter struct {
	r      reader
	n      uint64
	bounds base.Range
	dels   *Deletions
	// x is the node of the item, or 0 when the iterator is at no item. next
	// is the first node of the key after the key of the item.
	x, next uint64
	item    base.Item
}

var _ base.Iterator = (*Iter)(nil)

// Deletions returns the range deletions that overlap the range of the walk,
// at its number. The walk gives no key that they hide in the memtable. A
// reader of the older places hides the keys that they hold.
func (it *Iter) Deletions() *Deletions { return it.dels }

// First moves to the first item.
func (it *Iter) First() bool { return it.SeekGE(it.bounds.Lower) }

// SeekGE moves to the first item whose key is not before key.
func (it *Iter) SeekGE(key []byte) bool {
	if bytes.Compare(key, it.bounds.Lower) < 0 {
		key = it.bounds.Lower
	}
	return it.settle(it.r.seek(key, math.MaxUint64))
}

// Next moves to the next item.
func (it *Iter) Next() bool {
	if it.x == 0 {
		return false
	}
	return it.settle(it.next)
}

// settle moves to the first item at the node x or after it. x is the first
// node of its key, or 0.
//
// A node that Insert adds while the iterator walks has a larger number than
// the number of the iterator, so the iterator skips it, whether it meets it
// or not.
func (it *Iter) settle(x uint64) bool {
	r := &it.r
	for x != 0 {
		key := r.key(x)
		if !it.bounds.Upper.After(key) {
			break
		}
		// The nodes of key are in the descending order of their numbers.
		// The first one not larger than n is the write at n.
		var w uint64
		for ; x != 0 && bytes.Equal(r.key(x), key); x = r.link(x, 0) {
			if w == 0 && r.word(x, nodeSeq) <= it.n {
				w = x
			}
		}
		if w == 0 {
			continue
		}
		if s, ok := it.dels.Covering(key); ok && s > r.word(w, nodeSeq) {
			continue // a newer range deletion hides the write
		}
		it.x, it.next, it.item = w, x, r.item(w)
		return true
	}
	it.x, it.next, it.item = 0, 0, base.Item{}
	return false
}

// Item returns the item at which the iterator is. Its slices point into the
// memtable, and must not be changed.
func (it *Iter) Item() base.Item { return it.item }

// Err returns nil: a walk of a memtable does not fail.
func (it *Iter) Err() error { return nil }

// Close releases the iterator. It returns nil.
func (it *Iter) Close() error { return nil }
