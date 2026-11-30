// Package kv is the Table / State layer: a sorted key-value store. Store is
// the abstraction, and Open gives a Store on Pebble that reaches the disk
// through an internal/vfs FS. A Store on vfs.Mem keeps nothing on a disk,
// for a server that does not persist its data.
//
// The State Machine writes each entry as one Batch. Each batch carries an
// applied record: opaque bytes that name the entry. The Store keeps the
// applied record of the last batch apart from the keys, so that Get and Scan
// never show it.
//
// Write does not make a batch durable. Pebble runs without its own
// write-ahead log, because the Log Layer keeps the entries. Pebble writes the
// batches to the disk when it flushes, which it does when its memory fills up
// and when Flush or Close asks for it. So after a crash, the Store can hold
// any prefix of the batches that it got after the last Flush.
//
// A View reads the Store as it was at one point, while later batches change
// the Store. A View is a snapshot of Pebble. The Store uses no operation of
// Pebble that changes what a snapshot reads, such as an excise.
package kv

import "errors"

// Store is a sorted key-value store. The keys and the values are byte
// strings, and an empty key and an empty value are valid. The keys are in the
// order of bytes.Compare.
//
// When the Store finds that it cannot keep its data, for example when a
// flush fails, it breaks. Then every method returns the error that broke it.
// One call does not: a Write that waits for a flush when the Store breaks
// does not return. The Store that Open returns tells its owner of the break
// through the function OnBroken of its Options, and the owner stops the
// process.
type Store interface {
	Reader
	// View returns a View of the Store as it is now. The View reads every
	// batch that a Write made before, and no batch that a Write makes after.
	// The caller must close the View.
	View() (View, error)
	// Write makes all the writes of b at once, in the order of b. A later
	// write to a key replaces an earlier one, also in the same batch. When b
	// has an applied record, it replaces the applied record of the Store.
	// Write waits for a flush while the Store has too much data to flush.
	Write(b *Batch) error
	// Applied returns the applied record of the last batch that had one, or
	// nil when no batch had one.
	Applied() ([]byte, error)
	// Flush makes every batch that Write made durable.
	Flush() error
	// Close flushes, and then closes the Store and each View of it that is
	// open. After Close, every method of the Store and of its Views returns
	// ErrClosed. Close must not run at the same time as another method of the
	// Store or of a View, except a Write that does not return after the Store
	// broke, View, and Close of a View.
	Close() error
}

// Reader reads the keys of a Store or of a View.
type Reader interface {
	// Get returns the value at key. found is false when key has no value.
	Get(key []byte) (value []byte, found bool, err error)
	// Scan calls fn with each key from lower up to upper and its value, in
	// the order of the keys. lower is in the range, and upper is not. A nil
	// upper is after every key. fn must not keep key or value after it
	// returns. Scan stops at the first error of fn, and returns it.
	Scan(lower, upper []byte, fn func(key, value []byte) error) error
}

// View reads a Store as it was when Store.View returned it: the keys, their
// values, and the applied record. A later Write does not change what the View
// reads. This holds for a delete of a range too: the View reads the keys of
// the range as they were before the delete.
//
// Get, Scan, and Applied are safe for concurrent use, also while the Store
// writes. Close must not run at the same time as another method of the View.
// A View that stays open keeps the data that later batches replaced or
// deleted on the disk, so the caller closes it when it no longer reads.
type View interface {
	Reader
	// Applied returns the applied record of the last batch that had one
	// before the View, or nil when no batch had one.
	Applied() ([]byte, error)
	// Close releases the View. After Close, every method of the View returns
	// ErrClosed.
	Close() error
}

// ErrClosed is the error of a Store after Close.
var ErrClosed = errors.New("the key-value store is closed")

// Batch is a list of writes that a Store makes at once. The zero Batch has no
// writes. A Batch keeps its own copy of each key and value.
type Batch struct {
	ops     []op
	applied []byte
}

// op is one write of a Batch. A delete has a nil value. A delete of a range
// removes the keys from key up to end, and a nil end is after every key.
type op struct {
	key    []byte
	value  []byte
	delete bool
	ranged bool
	end    []byte
}

// Set writes value at key. It replaces the value that key has.
func (b *Batch) Set(key, value []byte) {
	b.ops = append(b.ops, op{key: clone(key), value: clone(value)})
}

// Delete removes key. A key that has no value stays without one.
func (b *Batch) Delete(key []byte) {
	b.ops = append(b.ops, op{key: clone(key), delete: true})
}

// DeleteRange removes every key from lower up to upper. lower is in the
// range, and upper is not. A nil upper is after every key.
func (b *Batch) DeleteRange(lower, upper []byte) {
	o := op{key: clone(lower), delete: true, ranged: true}
	if upper != nil {
		o.end = clone(upper)
	}
	b.ops = append(b.ops, o)
}

// SetApplied gives the batch the applied record. The Store keeps the record
// of the last batch that has one.
func (b *Batch) SetApplied(record []byte) { b.applied = clone(record) }

// clone returns a copy of b that is not nil, so that an empty key or value
// stays apart from no value.
func clone(b []byte) []byte { return append([]byte{}, b...) }
