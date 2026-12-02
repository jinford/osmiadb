package adjudicator

import (
	"bytes"
	"fmt"

	"github.com/osmiadb/osmia/internal/logentry"
)

// Request is a commit request: what a transaction read, what it wrote, and
// its outcome.
type Request struct {
	// Snapshot is the LSN of the state that the transaction read.
	Snapshot logentry.LSN
	// Reads are the ranges that the transaction read. The request aborts
	// when an entry after Snapshot wrote into one of them.
	Reads []Range
	// Writes are the ranges that the transaction declares as written. When
	// the request commits, its entry joins the history with them, and a
	// later request that read one of them conflicts with the entry.
	Writes []Range
	// Mutations are the mutations of the entry, without the marks.
	Mutations []logentry.Mutation
	// Marks are the writes of the values that the commit order fixes. The
	// entry has them after Mutations.
	Marks []Mark
	// Catalog is the catalog version that the mutations were built with:
	// the LSN of the state whose catalog built them. A request whose
	// catalog is older than the last catalog that the Adjudicator committed
	// gets BuildAgain.
	Catalog logentry.LSN
	// ChangesCatalog is true when the mutations change the catalog. The LSN
	// of the entry is then the catalog version that the later requests
	// must be built with.
	ChangesCatalog bool
}

// NoWrite reports whether the outcome of r is no write: r has no mutation
// and no mark. Such a request gets the conflict check only, and makes no
// entry. The outcome of a transaction that failed is no write, so that the
// failure is returned only when what the transaction read is still current.
func (r Request) NoWrite() bool { return len(r.Mutations) == 0 && len(r.Marks) == 0 }

// Range is the keys from Lower up to Upper, as opaque bytes. Lower is in the
// range, and Upper is not. A nil Upper is after every key. The Adjudicator
// compares ranges, and reads no key.
type Range struct {
	Lower, Upper []byte
}

// Point returns the range of key alone: Upper is key with a zero byte after
// it, the first key after key. Lower and Upper share one copy of key.
func Point(key []byte) Range {
	buf := make([]byte, len(key)+1)
	copy(buf, key)
	return Range{Lower: buf[:len(key):len(key)], Upper: buf}
}

// point reports whether r is the range of the key Lower alone.
func (r Range) point() bool {
	n := len(r.Lower)
	return len(r.Upper) == n+1 && r.Upper[n] == 0 && bytes.Equal(r.Upper[:n], r.Lower)
}

// empty reports whether r holds no key.
func (r Range) empty() bool { return r.Upper != nil && bytes.Compare(r.Lower, r.Upper) >= 0 }

// size returns the bytes that r counts in the history: the bytes of the key
// of a point, and the bytes of both ends of another range.
func (r Range) size() int64 {
	if r.point() {
		return int64(len(r.Lower))
	}
	return int64(len(r.Lower) + len(r.Upper))
}

// Mark is the write of a value that the commit order fixes. The Adjudicator
// fills the value when it appends the entry: the entry writes at Key the
// bytes of Prefix and then the value as an unsigned varint. So no code of
// the Query Processor runs while the Adjudicator decides a commit, and the
// Adjudicator knows no format of a value except the varint.
type Mark struct {
	Key    []byte
	Prefix []byte
	Value  Value
}

// Value is a value that the commit order fixes.
type Value uint8

// The values that a mark can hold.
const (
	// HighestObjectID is the highest object ID that the Adjudicator gave.
	// Each entry after the entry of the mark holds the same ID or a higher
	// one, so the counter of the object IDs does not go back in LSN order.
	HighestObjectID Value = iota + 1
)

// check returns an error when the Adjudicator cannot fill the mark.
func (m Mark) check() error {
	switch m.Value {
	case HighestObjectID:
		return nil
	}
	return fmt.Errorf("a mark has the value %d, which has no meaning", m.Value)
}

// Kind is the kind of an answer to a commit request.
type Kind uint8

// The kinds of the answers.
const (
	// Committed is the answer to a request that commits. For a request
	// with mutations, the Journal committed its entry at the LSN of the
	// answer. For a request with no write, no entry after its snapshot
	// wrote into its reads, and the LSN of the answer is 0.
	Committed Kind = iota + 1
	// Aborted is the answer to a request that does not commit. The answer
	// has the reason, and the LSN to read from: the state at that LSN has
	// the writes of every entry that the request conflicted with.
	Aborted
	// BuildAgain is the answer to a request whose mutations were built with
	// an older catalog than the last one. The Query Processor builds the
	// mutations again with the catalog of the answer, and sends the request
	// again. It does not read again.
	BuildAgain
	// Unknown is the answer to a request whose entry the Journal took, and
	// did not confirm. The entry may commit or not. The error of the answer
	// says why.
	Unknown
)

// Reason is the reason of an abort.
type Reason uint8

// The reasons of an abort.
const (
	// Conflict is the abort of a request when an entry after its snapshot
	// wrote into a range that it read.
	Conflict Reason = iota + 1
	// HistoryLimit is the abort of a request whose snapshot is before an
	// entry that the history dropped at its budget. The Adjudicator no
	// longer knows what that entry wrote.
	HistoryLimit
	// BeforeFloor is the abort of a request whose snapshot is before the
	// floor of the history: an entry of an earlier term can be after it.
	BeforeFloor
)

// Answer is the answer to a commit request.
type Answer struct {
	Kind Kind
	// LSN is the LSN of the entry of Committed, and the LSN to read from of
	// Aborted.
	LSN logentry.LSN
	// Reason is the reason of Aborted.
	Reason Reason
	// Catalog is the catalog version that BuildAgain asks for: the LSN of
	// the last entry that changed the catalog.
	Catalog logentry.LSN
	// Err is the error of Unknown.
	Err error
}
