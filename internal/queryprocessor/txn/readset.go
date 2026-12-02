package txn

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/types/keyenc"
)

// maxReadBytes is the limit of the size of the record of the reads of a
// transaction. A read of one key counts the bytes of the key. A read of a
// range counts the bytes of its first key and of the key after its last.
const maxReadBytes = 4 << 20

// Read is one read of a transaction that decides its conflicts: the keys
// from Lower up to Upper. Lower is in the range, and Upper is not. A nil
// Upper is after every key. A read of one key has the range of that key
// alone: Upper is the key with a zero byte after it, the first key after the
// key.
//
// A read also keeps the statement that read, and the object and the key
// that it read through: the kind of its keys, and the ID at their start.
type Read struct {
	// Step is the index of the statement that read, in its batch.
	Step int
	// Kind is the kind of the keys of the range. The rows of a table are
	// the keys of its primary key. It is the zero Kind when Lower has no
	// kind.
	Kind keys.Kind
	// Object is the ID of the object of the keys: the table of the rows,
	// the object of the descriptor, or the namespace of the name. It is 0
	// when the keys of the kind belong to no object, such as the key of
	// id_counter, and when Lower ends before the ID.
	Object uint64
	// Lower and Upper are the range.
	Lower, Upper []byte
	// point is true for the read of the key Lower alone.
	point bool
}

// size returns the size that the read adds to the record of the reads.
func (r Read) size() int {
	if r.point {
		return len(r.Lower)
	}
	return len(r.Lower) + len(r.Upper)
}

// pointRead returns the read of key alone by the statement step. Lower and
// Upper share one copy of key.
func pointRead(step int, key []byte) Read {
	kind, object := readObject(key)
	buf := make([]byte, len(key)+1)
	copy(buf, key)
	return Read{Step: step, Kind: kind, Object: object, Lower: buf[:len(key):len(key)], Upper: buf, point: true}
}

// spanRead returns the read of the range from lower up to upper by the
// statement step.
func spanRead(step int, lower, upper []byte) Read {
	kind, object := readObject(lower)
	r := Read{Step: step, Kind: kind, Object: object, Lower: append([]byte(nil), lower...)}
	if upper != nil {
		r.Upper = append([]byte(nil), upper...)
	}
	return r
}

// readObject returns the kind of key, and the ID of the object at its start.
// The ID is 0 when the keys of the kind do not begin with the ID of an
// object, and when key ends before the ID.
func readObject(key []byte) (keys.Kind, uint64) {
	kind, ok := keys.KindOf(key)
	if !ok {
		return keys.Kind{}, 0
	}
	switch kind {
	case keys.TableRow, keys.Descriptor, keys.Name:
		if id, _, err := keyenc.DecodeUint(key[len(kind.Tag()):]); err == nil {
			return kind, id
		}
	}
	return kind, 0
}

// readSet is the record of the reads of a transaction, in the order of the
// reads. It keeps each read as its own range, and never merges two.
type readSet struct {
	reads []Read
	// size is the size of the record: the sum of the sizes of the reads.
	size int
}

// key records the read of key by the statement step.
func (s *readSet) key(step int, key []byte) error { return s.add(pointRead(step, key)) }

// span records the read of the range from lower up to upper by the
// statement step.
func (s *readSet) span(step int, lower, upper []byte) error {
	return s.add(spanRead(step, lower, upper))
}

// add records r. It fails with TX_TOO_LARGE when the record would grow over
// its limit, and then keeps failing.
func (s *readSet) add(r Read) error {
	s.size += r.size()
	if s.size > maxReadBytes {
		return dberr.New(reasons.TxTooLarge, fmt.Sprintf("the record of the ranges that the transaction read reached %d bytes, over the limit of %d bytes", s.size, maxReadBytes),
			dberr.Field(reasons.MetadataLimit, "read_record"))
	}
	s.reads = append(s.reads, r)
	return nil
}
