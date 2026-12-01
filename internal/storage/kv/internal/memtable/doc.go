// Package memtable holds batches of writes in memory, for the reads at a
// sequence number and for the flush.
//
// # Batches
//
// A batch has a sequence number. The numbers of the batches of one memtable
// grow: each batch has a larger number than the batch before it, and the
// number 0 is no batch. Insert takes the operations of a batch in their
// order: a set of a key to a value, a delete of a key, and a delete of a
// range. The operations of a batch take effect in their order. A later write
// of a key replaces an earlier one. A range deletion removes the earlier
// writes of the batch in its range, and not the later ones.
//
// Insert first changes the batch into its range deletions and the writes
// that remain. A write remains when it is the last write of its key in the
// batch, and no range deletion that comes after it in the batch holds its
// key. A range whose lower bound is not before its upper bound is empty and
// deletes nothing, so Insert drops an empty range deletion: it is not in the
// memtable, and it is not in the count of the range deletions. The writes
// that remain and the range deletions all have the number of the batch.
//
// # Reads at a number
//
// A read at the number n reads the writes and the range deletions whose
// numbers are not larger than n. A range deletion hides the writes with a
// smaller number in its range, in this memtable and in every older place.
// It does not hide a write with the same number, which is a write of its own
// batch that remains, and it does not hide a write with a larger number.
//
// Get finds what the memtable knows of one key at n:
//
//  1. It takes the write of the key with the largest number not larger
//     than n, and the range deletion with the largest number not larger than
//     n that holds the key.
//  2. When the range deletion has the larger number, the key is deleted
//     (RangeDeleted).
//  3. When there is a write, the write is the state of the key: a value or a
//     delete mark (Written).
//  4. When there is no write and there is a range deletion, the key is
//     deleted (RangeDeleted).
//  5. When there is neither, the state of the key is in the older places
//     (LookBelow).
//
// Walk gives, in the order of the keys of a range, the write of each key
// with the largest number not larger than n, when no range deletion with a
// larger number not larger than n holds the key. Newest is the walk at the
// last number over every key: the input of the flush. DeletionsAt gives the
// range deletions that a read at n sees, cut into pieces that do not
// overlap, so that a reader can hide the keys of the older places.
//
// # Visibility and the memory model
//
// One goroutine at a time calls Insert and Freeze. Any number of goroutines
// read at the same time as Insert, with no lock. The package relies on the
// rules of sync/atomic in the Go memory model:
//
//   - Insert writes every word and byte of an item, and of a range deletion,
//     before an atomic store makes it reachable: the store of a link of the
//     list, or of the newest range deletion. A reader reaches an item only
//     through an atomic load of such a word, so it sees the item whole.
//   - Insert stores the number of the batch in an atomic, Last, after it has
//     made every item and every range deletion of the batch reachable. This
//     store publishes the batch. A read loads Last first, and reads at the
//     smaller of n and Last.
//
// So a read sees a batch whole or not at all. While Insert runs, the items
// of its batch are in the list, but their number is larger than the Last
// that a read loaded, so the read skips them.
//
// # Memory
//
// The items are in chunks of []uint64 and []byte, which hold no pointers,
// so the garbage collector does not trace the items. An address is the index
// of a chunk in its upper 32 bits and an offset in the chunk in its lower 32
// bits. The address 0 is no address: the first word of the first chunk of
// words is not used. The chunks never move. When Insert adds a chunk, it
// publishes the list of the chunks with an atomic store before it makes an
// item in the chunk reachable. A reader that meets an address past the end
// of its copy of the list loads the list again.
//
// A chunk is twice as large as the chunk before it of its kind, from 4 KiB
// up to 256 KiB. The bytes of one item, or of the bounds of one range
// deletion, get a chunk of their own when they are more than 64 KiB.
//
// An item is a node of a skip list, in the order of the keys and, for one
// key, in the descending order of the numbers. A node is these words:
//
//	word  field
//	0     the number of the batch
//	1     the kind (bits 0 to 7), the height h (bits 8 to 15), and 1 in
//	      bit 16 for a large value
//	2     the address of the bytes of the key, followed by a value that is
//	      not large
//	3     the length of the key
//	4     the length of a value that is not large, or the index of a large
//	      value
//	5     h links, one for each level of the skip list
//
// The heights come from a generator with a fixed seed, so the same batches
// give the same list.
//
// A range deletion is these words, in a list from the newest to the oldest:
//
//	word  field
//	0     the number of the batch
//	1     the address of the bytes of the lower bound, followed by the upper
//	      bound
//	2     the length of the lower bound
//	3     the length of the upper bound, or 1<<64-1 for no upper bound
//	4     the address of the range deletion before it, or 0
//
// A value whose length is not less than the threshold of a large value is
// not copied. The memtable keeps the slice that the batch holds, in a list
// of slices. The garbage collector traces only the lists: one slice for each
// chunk, and one slice for each large value. Each large value has at least
// the threshold of bytes, so there are at most Size divided by the threshold
// of them, which is 1,024 in a memtable of 16 MiB.
//
// Size is the bytes of the chunks and of the large values. The freeze makes
// the memtable refuse more batches. Reads go on after it.
package memtable
