package adjudicator

import (
	"bytes"
	"slices"
	"sort"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/format/logentry"
)

// maxHistoryBytes is the budget of the history, for one shard: the bytes of
// the write ranges of its entries, counted as rangeSize counts them.
const maxHistoryBytes = 128 << 20

// history is the history of the entries that the Adjudicator appended: a FIFO
// eviction queue of entries ordered by LSN paired with two maxLSN-augmented
// Interval B-Trees. Separating single-key point writes ([k, k\x00)) from wide
// spans prevents an old wide DeleteRange (lsn <= snapshot) from inflating
// maxEnd on internal nodes that hold newer point writes.
//
// Each tree deduplicates identical (Lower, Upper) intervals by storing only
// the highest live LSN. On FIFO eviction of an entry, an interval is deleted
// from its tree only when its stored LSN still equals the evicted entry's LSN.
//
// The history starts empty, with its floor at the last entry before the term.
// After each entry, it drops its oldest entries while their ranges have more
// bytes than its budget. The budget alone decides what it keeps. Only the
// holder of the token of serial uses it.
type history struct {
	// entries is a circular FIFO queue of live entries, ordered by LSN.
	entries []fifoEntry
	head    int
	count   int
	// points indexes live single-key writes ([k, k\x00)).
	points intervalTree
	// spans indexes live non-point write ranges.
	spans intervalTree
	// floor is the LSN of the last entry before the term. The history knows
	// the writes of each entry after floor that it did not drop.
	floor logentry.LSN
	// limited is the LSN of the last entry that the history dropped at its
	// budget, or 0 when it dropped none.
	limited logentry.LSN
	// size is the sum of the sizes of live entries.
	size int64
	// max is the budget of size.
	max int64
}

// fifoEntry is one live entry in the FIFO eviction queue.
type fifoEntry struct {
	lsn    logentry.LSN
	writes []commitrequest.Range
	size   int64
}

// add adds the entry at lsn, which wrote writes. lsn is after the LSN of
// every entry of h. Then add drops the oldest entries while the size of h is
// over its budget.
func (h *history) add(lsn logentry.LSN, writes []commitrequest.Range) {
	var kept []commitrequest.Range
	var size int64
	for _, r := range writes {
		if empty(r) {
			continue
		}
		if kept == nil {
			kept = make([]commitrequest.Range, 0, len(writes))
		}
		kept = append(kept, r)
		size += rangeSize(r)
	}
	if size > h.max {
		h.clear()
		h.limited = lsn
		return
	}
	for _, r := range kept {
		if point(r) {
			h.points.upsert(r, lsn)
		} else {
			h.spans.upsert(r, lsn)
		}
	}
	h.pushEntry(fifoEntry{lsn: lsn, writes: kept, size: size})
	h.size += size
	for h.size > h.max && h.count > 0 {
		evicted := h.popEntry()
		h.size -= evicted.size
		h.limited = evicted.lsn
		for _, r := range evicted.writes {
			if point(r) {
				h.points.deleteIfLSN(r, evicted.lsn)
			} else {
				h.spans.deleteIfLSN(r, evicted.lsn)
			}
		}
	}
}

func (h *history) clear() {
	h.entries = nil
	h.head = 0
	h.count = 0
	h.points = intervalTree{}
	h.spans = intervalTree{}
	h.size = 0
}

func (h *history) pushEntry(e fifoEntry) {
	if h.count == len(h.entries) {
		newCap := max(16, len(h.entries)*2)
		buf := make([]fifoEntry, newCap)
		if h.count > 0 {
			n := copy(buf, h.entries[h.head:])
			copy(buf[n:], h.entries[:h.head])
		}
		h.entries = buf
		h.head = 0
	}
	idx := (h.head + h.count) % len(h.entries)
	h.entries[idx] = e
	h.count++
}

func (h *history) popEntry() fifoEntry {
	e := h.entries[h.head]
	h.entries[h.head] = fifoEntry{}
	h.head = (h.head + 1) % len(h.entries)
	h.count--
	if h.count == 0 {
		h.head = 0
		if len(h.entries) > 64 {
			h.entries = nil
		}
	} else if len(h.entries) > 64 && h.count*4 < len(h.entries) {
		newCap := max(64, len(h.entries)/2)
		buf := make([]fifoEntry, newCap)
		if h.head+h.count <= len(h.entries) {
			copy(buf, h.entries[h.head:h.head+h.count])
		} else {
			n := copy(buf, h.entries[h.head:])
			copy(buf[n:], h.entries[:h.count-n])
		}
		h.entries = buf
		h.head = 0
	}
	return e
}

// overlapsAfter reports whether any live write range committed after snapshot
// overlaps r.
func (h *history) overlapsAfter(r commitrequest.Range, snapshot logentry.LSN) bool {
	if empty(r) {
		return false
	}
	return h.points.overlapsAfter(r, snapshot) || h.spans.overlapsAfter(r, snapshot)
}

// overlapsAfterWithVisits behaves like overlapsAfter and also returns the
// total number of B-Tree nodes visited across both trees.
func (h *history) overlapsAfterWithVisits(r commitrequest.Range, snapshot logentry.LSN) (bool, int) {
	if empty(r) {
		return false, 0
	}
	var visits int
	if h.points.overlapsAfterWithVisits(r, snapshot, &visits) {
		return true, visits
	}
	if h.spans.overlapsAfterWithVisits(r, snapshot, &visits) {
		return true, visits
	}
	return false, visits
}

// check returns the reason of the abort of a request that read reads on the
// state at snapshot, the index in reads of the earliest conflicting read for
// Conflict, and false when the request does not abort.
func (h *history) check(snapshot logentry.LSN, reads []commitrequest.Range) (commitrequest.Reason, int, bool) {
	if snapshot < h.floor {
		return commitrequest.BeforeFloor, 0, true
	}
	if snapshot < h.limited {
		return commitrequest.HistoryLimit, 0, true
	}
	for i, r := range reads {
		if h.overlapsAfter(r, snapshot) {
			return commitrequest.Conflict, i, true
		}
	}
	return 0, 0, false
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
