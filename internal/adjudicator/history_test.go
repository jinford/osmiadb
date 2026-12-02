package adjudicator

import (
	"testing"

	"github.com/osmiadb/osmia/internal/format/logentry"
)

// A set of ranges holds the key of a point, the keys of a range up to its
// end, and every key after the start of a range with no end. A range with no
// key overlaps nothing. Both ways of the search, from the smaller set, give
// the same answers.
func TestASetOfRangesHoldsTheKeysOfEachRange(t *testing.T) {
	set := newRangeSet([]Range{
		{Lower: []byte("\x01c"), Upper: []byte("\x01f")},
		Point([]byte("\x01a")),
		{Lower: []byte("\x01d"), Upper: []byte("\x01e")},
		{Lower: []byte("\x01x")},
		{Lower: []byte("\x01m"), Upper: []byte("\x01m")},
	})
	if n := len(set.ranges); n != 4 {
		t.Fatalf("the set has %d ranges, want 4 without the empty one", n)
	}
	for key, want := range map[string]bool{
		"\x01":      false,
		"\x01a":     true,
		"\x01a\x00": false,
		"\x01b":     false,
		"\x01c":     true,
		"\x01e":     true,
		"\x01ez":    true,
		"\x01f":     false,
		"\x01m":     false,
		"\x01w":     false,
		"\x01x":     true,
		"\x02":      true,
	} {
		one := newRangeSet([]Range{Point([]byte(key))})
		if got := set.overlaps(one); got != want {
			t.Errorf("the set overlaps the point %q: %t, want %t", key, got, want)
		}
		// More points than ranges search the points for each range.
		many := []Range{Point([]byte(key))}
		for _, more := range []string{"\xff1", "\xff2", "\xff3", "\xff4", "\xff5"} {
			many = append(many, Point([]byte(key+more)))
		}
		wantMany := false
		for _, p := range many {
			for _, r := range set.ranges {
				wantMany = wantMany || overlap(p, r)
			}
		}
		if got := set.overlaps(newRangeSet(many)); got != wantMany || (want && !got) {
			t.Errorf("the set overlaps the points after %q: %t, want %t", key, got, wantMany)
		}
	}
	span := newRangeSet([]Range{{Lower: []byte("\x01b"), Upper: []byte("\x01c")}})
	if !set.overlaps(newRangeSet([]Range{{Lower: []byte("\x01b"), Upper: []byte("\x01d")}})) || set.overlaps(span) {
		t.Error("a range that holds the start of a range of the set must overlap it, and a range between two ranges of the set must not")
	}
}

// historyMetrics records the last size of the history.
type historyMetrics struct{ size int64 }

func (m *historyMetrics) TxHistorySize(bytes int64) { m.size = bytes }

// The history keeps its size within its budget: after each entry, it drops
// the oldest entries while the size is over the budget, and reports the size
// to its metric. A snapshot before an entry that the budget dropped aborts
// with HistoryLimit, also when no kept entry wrote into its reads. A
// snapshot at the dropped entry does not.
func TestTheHistoryKeepsItsSizeWithinItsBudget(t *testing.T) {
	m := &historyMetrics{}
	j := newJournal(0)
	a := Start(Config{Journal: j, Clock: fixedClock{}, Metrics: m})
	a.history.max = 10
	reads := points("\x01z")
	type state struct {
		size    int64
		limited logentry.LSN
		entries int
	}
	check := func(what string, want state) {
		t.Helper()
		if got := (state{a.history.size, a.history.limited, len(a.history.entries)}); got != want || m.size != want.size {
			t.Errorf("after %s: %+v and the metric %d, want %+v", what, got, m.size, want)
		}
	}
	commit(t, a, write(0, "\x01a", "\x01b"))
	check("4 bytes", state{size: 4, entries: 1})
	commit(t, a, write(1, "\x01cdefg"))
	check("10 bytes, at the budget", state{size: 10, entries: 2})
	if ans := commit(t, a, Request{Snapshot: 0, Reads: reads}); ans.Kind != Committed {
		t.Errorf("a snapshot before every entry at the budget got %+v, want Committed", ans)
	}
	commit(t, a, write(2, "\x01g"))
	check("12 bytes, over the budget", state{size: 8, limited: 1, entries: 2})
	if ans := commit(t, a, Request{Snapshot: 0, Reads: reads}); ans.Kind != Aborted || ans.Reason != HistoryLimit || ans.LSN != 3 {
		t.Errorf("a snapshot before the entry that the budget dropped got %+v, want HistoryLimit that reads from LSN 3", ans)
	}
	if ans := commit(t, a, Request{Snapshot: 1, Reads: reads}); ans.Kind != Committed {
		t.Errorf("a snapshot at the entry that the budget dropped got %+v, want Committed", ans)
	}
	commit(t, a, write(3, "\x01hijklmnopq"))
	check("an entry of 11 bytes", state{size: 0, limited: 4, entries: 0})
	if ans := commit(t, a, Request{Snapshot: 3, Reads: reads}); ans.Kind != Aborted || ans.Reason != HistoryLimit {
		t.Errorf("a snapshot before the entry over the budget by itself got %+v, want HistoryLimit", ans)
	}
}
