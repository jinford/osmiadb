package base

// Item is one item: a key, and a value, a delete mark, or a reference to a
// value in a value file. Value is set only for KindValue, and Ref only for
// KindValueRef.
type Item struct {
	Key   []byte
	Kind  Kind
	Value []byte
	Ref   ValueRef
}

// Iterator walks items in the order of their keys, with no key twice. The
// memtable, the data file, and the merges give their items through it.
//
// First, Last, SeekGE, SeekLT, Next, and Prev report whether the iterator is
// at an item. When one of them reports false, the iterator is before its first
// item, past its last item, or failed, and Err returns the error. The slices
// of Item are valid until the next call of First, Last, SeekGE, SeekLT, Next,
// Prev, or Close. An Iterator is for one goroutine.
type Iterator interface {
	// First moves to the first item.
	First() bool
	// Last moves to the last item.
	Last() bool
	// SeekGE moves to the first item whose key is not before key.
	SeekGE(key []byte) bool
	// SeekLT moves to the last item whose key is before key.
	SeekLT(key []byte) bool
	// Next moves to the next item.
	Next() bool
	// Prev moves to the previous item.
	Prev() bool
	// Item returns the item at which the iterator is. It must be called only
	// after a move that reported true.
	Item() Item
	// Err returns the error that stopped the iterator, or nil.
	Err() error
	// Close releases the iterator, and returns the error of Err.
	Close() error
}

// GroupFunc returns the length of the prefix of key that names its group. It
// returns the same length for the same key, and a length from 0 to len(key).
// The owner of the storage engine gives it when it opens the engine.
type GroupFunc func(key []byte) int
