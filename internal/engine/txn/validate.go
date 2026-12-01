package txn

import (
	"bytes"
	"errors"
	"slices"
	"sort"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/testport"
)

// errConflict is the failure of the commit of a transaction that conflicts:
// a transaction that committed after its snapshot wrote a key in a range
// that it read. Its writes are not in an entry.
var errConflict = errors.New("a transaction that committed after the snapshot of the transaction wrote into a range that the transaction read")

// defectNoConflictCheck is the defect of the test-only build that makes the
// leader check no conflict on the rows that a transaction read, so that a
// transaction commits on rows that a later commit changed. The reads of the
// catalog still conflict.
const defectNoConflictCheck = "commit_without_conflict_check"

// readIndex holds the ranges of the reads of a transaction in the order of
// their first keys, so that a check finds the ranges that hold a key with a
// binary search.
type readIndex struct {
	reads []Read
	// reach holds, for each i, the largest Upper of reads[:i+1], and nil
	// when one of them has no Upper. A key at or after the first key of
	// reads[i] is in one of reads[:i+1] when it is before reach[i].
	reach [][]byte
}

// newReadIndex returns the index of the ranges of reads.
func newReadIndex(reads []Read) *readIndex {
	sorted := slices.Clone(reads)
	if testport.Enabled && testport.Defect(defectNoConflictCheck) {
		sorted = slices.DeleteFunc(sorted, func(r Read) bool { return r.Kind == keys.TableRow })
	}
	slices.SortFunc(sorted, func(a, b Read) int { return bytes.Compare(a.Lower, b.Lower) })
	reach := make([][]byte, len(sorted))
	var last []byte
	for i, r := range sorted {
		if i == 0 || (last != nil && (r.Upper == nil || bytes.Compare(r.Upper, last) > 0)) {
			last = r.Upper
		}
		reach[i] = last
	}
	return &readIndex{reads: sorted, reach: reach}
}

// overlaps reports whether a key of keys, which are in order, is in a range
// of the reads. It searches the smaller of the two in the larger.
func (x *readIndex) overlaps(keys []string) bool {
	if len(x.reads) == 0 || len(keys) == 0 {
		return false
	}
	if len(keys) <= len(x.reads) {
		return slices.ContainsFunc(keys, x.holds)
	}
	return slices.ContainsFunc(x.reads, func(r Read) bool {
		i := sort.SearchStrings(keys, string(r.Lower))
		return i < len(keys) && (r.Upper == nil || keys[i] < string(r.Upper))
	})
}

// holds reports whether key is in a range of the reads.
func (x *readIndex) holds(key string) bool {
	// i is the number of the reads whose first key is at or before key.
	i := sort.Search(len(x.reads), func(i int) bool { return string(x.reads[i].Lower) > key })
	if i == 0 {
		return false
	}
	reach := x.reach[i-1]
	return reach == nil || key < string(reach)
}

// checkPreconditions checks the preconditions of tx on the state at its
// snapshot. It returns the reads of the checks, and in failure the error of
// the first condition that does not hold. When no transaction wrote into the
// reads of the checks after the snapshot, the state at the commit gives the
// same answers. It returns err when a check could not read the state.
func (t *Tx) checkPreconditions() (reads []Read, failure, err error) {
	r := &recorder{state: t.view}
	for _, p := range t.preconditions {
		r.step = p.step
		if failure := p.Check(r); failure != nil {
			if r.err != nil {
				return nil, nil, r.err
			}
			return r.reads, failure, nil
		}
	}
	return r.reads, nil, nil
}

// recorder is a kv.Reader that keeps the reads of the checks of the
// preconditions of a transaction. Its record has no limit of its size: the
// preconditions read a few keys of the catalog.
type recorder struct {
	state kv.Reader
	step  int
	reads []Read
	// err is the first failure to read the state.
	err error
}

var _ kv.Reader = (*recorder)(nil)

func (r *recorder) Get(key []byte) ([]byte, bool, error) {
	r.reads = append(r.reads, pointRead(r.step, key))
	value, found, err := r.state.Get(key)
	if err != nil {
		return nil, false, r.failed(err)
	}
	return value, found, nil
}

func (r *recorder) Scan(lower, upper []byte, fn func(key, value []byte) error) error {
	r.reads = append(r.reads, spanRead(r.step, lower, upper))
	failed := false
	err := r.state.Scan(lower, upper, func(key, value []byte) error {
		if err := fn(key, value); err != nil {
			failed = true
			return err
		}
		return nil
	})
	if err != nil && !failed {
		return r.failed(err)
	}
	return err
}

// failed keeps err as the failure to read the state, and returns it.
func (r *recorder) failed(err error) error {
	if r.err == nil {
		r.err = err
	}
	return err
}
