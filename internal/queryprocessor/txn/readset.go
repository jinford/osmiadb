package txn

import (
	"encoding/binary"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/testkit/testport"
)

// defectFirstTableOnly is the defect of the test-only build that makes a
// statement record the reads of the rows of only the first table whose rows
// it reads.
const defectFirstTableOnly = "statement_records_first_table_only"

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
	// the keys of its primary key, and a read by a unique constraint or an
	// index reads the keys of its entries. It is the zero Kind when Lower
	// has no kind.
	Kind keys.Kind
	// Object is the ID of the object of the keys: the table of the rows or
	// of the entries, the object of the descriptor, or the namespace of the
	// name. It is 0 when the keys of the kind belong to no object, such as
	// the key of id_counter, and when Lower ends before the ID.
	Object uint64
	// Lower and Upper are the range.
	Lower, Upper []byte
	// point is true for the read of the key Lower alone.
	point bool
}

// size returns the size of the read in the record of the reads, by the rule
// of the account.
func (r Read) size() int64 {
	if r.point {
		return account.KeyReadSize(r.Lower)
	}
	return account.RangeReadSize(r.Lower, r.Upper)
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
	kind, id, ok := keyspace.GroupID(key)
	switch kind {
	case keys.TableRow, keys.IndexEntry, keys.UniqueEntry, keys.Descriptor, keys.Name:
		if ok {
			return kind, id
		}
	}
	return kind, 0
}

// tableData reports whether the keys of the kind kind are the data of the
// rows of a table: its rows, and the entries of its unique constraints and
// of its indexes.
func tableData(kind keys.Kind) bool {
	return kind == keys.TableRow || kind == keys.IndexEntry || kind == keys.UniqueEntry
}

// readSet is the record of the reads of a transaction, in the order of the
// reads. It keeps each read as its own range, and never merges two. A
// statement that reads one range several times, as a join does for each row
// of the tables before a table, records the range once: a range that the
// statement recorded before adds nothing to the record. The account of the
// transaction counts the reads.
type readSet struct {
	acct  *account.Transaction
	reads []Read
	// step is the statement of spans, and spans holds the ranges that the
	// statement step recorded, each as the key that spanKey gives.
	step  int
	spans map[string]struct{}
	// buf is the buffer of the key of a range.
	buf []byte
	// firstStep is the statement of first, the table of the first rows that
	// it read, which the defect defectFirstTableOnly keeps.
	firstStep int
	first     uint64
}

// laterTable reports whether the defect defectFirstTableOnly drops the read
// of key by the statement step: a read of the rows or of the entries of a
// table other than the first table whose rows or entries the statement
// read.
func (s *readSet) laterTable(step int, key []byte) bool {
	if !testport.Enabled || !testport.Defect(defectFirstTableOnly) {
		return false
	}
	kind, object := readObject(key)
	if !tableData(kind) || object == 0 {
		return false
	}
	if s.first == 0 || s.firstStep != step {
		s.firstStep, s.first = step, object
		return false
	}
	return object != s.first
}

// key records the read of key by the statement step. It fails when the
// account refuses the read, and then records nothing.
func (s *readSet) key(step int, key []byte) error {
	if s.laterTable(step, key) {
		return nil
	}
	if err := s.acct.ReadKey(key); err != nil {
		return err
	}
	s.reads = append(s.reads, pointRead(step, key))
	return nil
}

// span records the read of the range from lower up to upper by the
// statement step, unless the statement recorded the same range before. It
// fails as key does.
func (s *readSet) span(step int, lower, upper []byte) error {
	if s.laterTable(step, lower) {
		return nil
	}
	if s.spans == nil || s.step != step {
		s.step, s.spans = step, map[string]struct{}{}
	}
	s.buf = spanKey(s.buf[:0], lower, upper)
	if _, ok := s.spans[string(s.buf)]; ok {
		return nil
	}
	if err := s.acct.ReadRange(lower, upper); err != nil {
		return err
	}
	s.spans[string(s.buf)] = struct{}{}
	s.reads = append(s.reads, spanRead(step, lower, upper))
	return nil
}

// spanKey appends to dst a key that only the range from lower up to upper
// has in the record, and returns it: the length of lower, lower, and upper.
// A range with no upper end has no byte of upper, as its read in the record
// has none.
func spanKey(dst, lower, upper []byte) []byte {
	dst = binary.AppendUvarint(dst, uint64(len(lower)))
	dst = append(dst, lower...)
	return append(dst, upper...)
}
