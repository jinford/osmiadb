package adjudicator

import (
	"bytes"
	"cmp"
	"slices"
	"sort"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/format/logentry"
)

// maxHistoryBytes is the budget of the history, for the whole instance: the
// bytes of the write ranges of its entries, counted as rangeSize counts
// them.
const maxHistoryBytes = 128 << 20

// history is the history of the entries that the Adjudicator appended: for
// each entry, its LSN and its write ranges. A request conflicts when an entry
// after its snapshot wrote into a range that it read. The history keeps each
// range as the request declared it, and never merges two ranges.
//
// The history starts empty, with its floor at the last entry before the
// term. After each entry, it drops its oldest entries while their ranges
// have more bytes than its budget. The budget alone decides what it keeps.
// Only the holder of the token of serial uses it.
type history struct {
	// entries are in the order of their LSNs.
	entries []historyEntry
	// floor is the LSN of the last entry before the term. The history knows
	// the writes of each entry after floor that it did not drop.
	floor logentry.LSN
	// limited is the LSN of the last entry that the history dropped at its
	// budget, or 0 when it dropped none.
	limited logentry.LSN
	// size is the sum of the sizes of entries.
	size int64
	// max is the budget of size.
	max int64
}

// historyEntry is the writes of one entry.
type historyEntry struct {
	lsn    logentry.LSN
	writes *rangeSet
}

// add adds the entry at lsn, which wrote writes. lsn is after the LSN of
// every entry of h. Then add drops the oldest entries while the size of h is
// over its budget.
func (h *history) add(lsn logentry.LSN, writes *rangeSet) {
	h.entries = append(h.entries, historyEntry{lsn: lsn, writes: writes})
	h.size += writes.size
	n := 0
	for h.size > h.max && n < len(h.entries) {
		h.size -= h.entries[n].writes.size
		n++
	}
	if n == 0 {
		return
	}
	h.limited = h.entries[n-1].lsn
	m := copy(h.entries, h.entries[n:])
	clear(h.entries[m:])
	h.entries = h.entries[:m]
}

// check returns the reason of the abort of a request that read reads on the
// state at snapshot, and false when the request does not abort. For the
// reason Conflict, it also returns the writes of the entries from the first
// entry after snapshot that wrote into reads up to the last entry, in a new
// slice: every entry that wrote into reads is among them. A set of ranges
// does not change after the history takes it, so the caller reads them
// after it gives back the token of serial.
func (h *history) check(snapshot logentry.LSN, reads *rangeSet) (commitrequest.Reason, []*rangeSet, bool) {
	if snapshot < h.floor {
		return commitrequest.BeforeFloor, nil, true
	}
	if snapshot < h.limited {
		return commitrequest.HistoryLimit, nil, true
	}
	i, _ := slices.BinarySearchFunc(h.entries, snapshot+1, func(e historyEntry, lsn logentry.LSN) int {
		return cmp.Compare(e.lsn, lsn)
	})
	for j, e := range h.entries[i:] {
		if reads.overlaps(e.writes) {
			later := make([]*rangeSet, 0, len(h.entries)-i-j)
			for _, e := range h.entries[i+j:] {
				later = append(later, e.writes)
			}
			return commitrequest.Conflict, later, true
		}
	}
	return 0, nil, false
}

// point reports whether r is the range of the key Lower alone.
func point(r commitrequest.Range) bool {
	n := len(r.Lower)
	return len(r.Upper) == n+1 && r.Upper[n] == 0 && bytes.Equal(r.Upper[:n], r.Lower)
}

// empty reports whether r holds no key.
func empty(r commitrequest.Range) bool {
	return r.Upper != nil && bytes.Compare(r.Lower, r.Upper) >= 0
}

// rangeSize returns the bytes that r counts in the history: the bytes of the
// key of a point, and the bytes of both ends of another range.
func rangeSize(r commitrequest.Range) int64 {
	if point(r) {
		return int64(len(r.Lower))
	}
	return int64(len(r.Lower) + len(r.Upper))
}

// rangeSet holds ranges in the order of their first keys, so that a check
// finds the ranges that overlap a range with a binary search. A set does not
// change after newRangeSet returns it.
type rangeSet struct {
	ranges []commitrequest.Range
	// reach holds, for each i, the largest Upper of ranges[:i+1], and nil
	// when one of them has no Upper. A range that starts before the end of
	// ranges[i] overlaps one of ranges[:i+1] when it ends after reach[i].
	reach [][]byte
	// size is the sum of the sizes of the ranges.
	size int64
}

// newRangeSet returns the set of ranges. It leaves out the ranges that hold
// no key. It does not change ranges.
func newRangeSet(ranges []commitrequest.Range) *rangeSet {
	sorted := make([]commitrequest.Range, 0, len(ranges))
	var size int64
	for _, r := range ranges {
		if !empty(r) {
			sorted = append(sorted, r)
			size += rangeSize(r)
		}
	}
	slices.SortFunc(sorted, func(a, b commitrequest.Range) int { return bytes.Compare(a.Lower, b.Lower) })
	reach := make([][]byte, len(sorted))
	var last []byte
	for i, r := range sorted {
		if i == 0 || (last != nil && (r.Upper == nil || bytes.Compare(r.Upper, last) > 0)) {
			last = r.Upper
		}
		reach[i] = last
	}
	return &rangeSet{ranges: sorted, reach: reach, size: size}
}

// overlaps reports whether a range of s overlaps a range of o. It searches
// the ranges of the smaller set in the larger one.
func (s *rangeSet) overlaps(o *rangeSet) bool {
	small, large := s, o
	if len(small.ranges) > len(large.ranges) {
		small, large = large, small
	}
	if len(small.ranges) == 0 {
		return false
	}
	return slices.ContainsFunc(small.ranges, large.holds)
}

// holds reports whether r overlaps a range of s.
func (s *rangeSet) holds(r commitrequest.Range) bool {
	// i is the number of the ranges that start before the end of r.
	i := len(s.ranges)
	if r.Upper != nil {
		i = sort.Search(len(s.ranges), func(i int) bool { return bytes.Compare(s.ranges[i].Lower, r.Upper) >= 0 })
	}
	if i == 0 {
		return false
	}
	reach := s.reach[i-1]
	return reach == nil || bytes.Compare(reach, r.Lower) > 0
}
