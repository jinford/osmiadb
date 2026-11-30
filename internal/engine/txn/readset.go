package txn

import "bytes"

// Read is one read of a transaction that decides its conflicts: the keys
// from Lower up to Upper. Lower is in the range, and Upper is not. A nil
// Upper is after every key. A read of one key has the range of that key
// alone: Upper is the key with a zero byte after it, the first key after the
// key.
type Read struct {
	// Step is the index of the statement that read, in its batch.
	Step         int
	Lower, Upper []byte
}

// readSet is the record of the reads of a transaction, in the order of the
// reads. It keeps each read as its own range, and never merges two.
type readSet struct {
	reads []Read
}

// key records the read of key by the statement step.
func (s *readSet) key(step int, key []byte) {
	s.reads = append(s.reads, Read{Step: step, Lower: bytes.Clone(key), Upper: append(bytes.Clone(key), 0)})
}

// span records the read of the range from lower up to upper by the
// statement step.
func (s *readSet) span(step int, lower, upper []byte) {
	r := Read{Step: step, Lower: bytes.Clone(lower)}
	if upper != nil {
		r.Upper = bytes.Clone(upper)
	}
	s.reads = append(s.reads, r)
}
