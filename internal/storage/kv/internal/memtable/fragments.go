package memtable

import (
	"bytes"
	"cmp"
	"slices"
	"sort"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// span is a range that is not empty, with a priority: the number of the
// batch of a range deletion, or the position of a range deletion in its
// batch.
type span struct {
	r    base.Range
	prio uint64
}

// fragments are the pieces of some spans, in the order of their keys. The
// pieces do not overlap, and the keys that no span holds are in no piece.
// Each piece holds the largest priority of the spans that hold its keys.
// Two pieces that touch have different priorities.
type fragments []span

// fragment cuts spans into fragments. Its time is O(s log s) for s spans.
func fragment(spans []span) fragments {
	if len(spans) == 0 {
		return nil
	}
	bounds := make([][]byte, 0, 2*len(spans))
	for _, s := range spans {
		bounds = append(bounds, s.r.Lower)
		if k, ok := s.r.Upper.Key(); ok {
			bounds = append(bounds, k)
		}
	}
	slices.SortFunc(bounds, bytes.Compare)
	bounds = slices.CompactFunc(bounds, bytes.Equal)
	// The piece i is from bounds[i] up to bounds[i+1], and the last piece is
	// from the last bound up to no upper bound.
	n := len(bounds)
	index := func(k []byte) int {
		i, _ := slices.BinarySearchFunc(bounds, k, bytes.Compare)
		return i
	}
	// The spans give their priority to the pieces from the largest priority
	// down, and each piece takes the first one. next[i] is a piece from
	// which the search for the first piece at i or after it without a
	// priority goes on, or i itself when the piece i has none.
	order := make([]int, len(spans))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(spans[b].prio, spans[a].prio) })
	prio := make([]uint64, n)
	set := make([]bool, n)
	next := make([]int, n+1)
	for i := range next {
		next[i] = i
	}
	find := func(i int) int {
		for next[i] != i {
			next[i] = next[next[i]]
			i = next[i]
		}
		return i
	}
	for _, o := range order {
		s := spans[o]
		hi := n
		if k, ok := s.r.Upper.Key(); ok {
			hi = index(k)
		}
		for i := find(index(s.r.Lower)); i < hi; i = find(i) {
			prio[i], set[i] = s.prio, true
			next[i] = i + 1
		}
	}
	var out fragments
	for i := range n {
		if !set[i] {
			continue
		}
		upper := base.NoUpper()
		if i+1 < n {
			upper = base.UpperAt(bounds[i+1])
		}
		if l := len(out) - 1; l >= 0 && out[l].prio == prio[i] && i > 0 && set[i-1] {
			out[l].r.Upper = upper // the piece before touches this one
			continue
		}
		out = append(out, span{r: base.Range{Lower: bounds[i], Upper: upper}, prio: prio[i]})
	}
	return out
}

// covering returns the priority of the piece that holds key. ok is false
// when no piece holds key.
func (f fragments) covering(key []byte) (prio uint64, ok bool) {
	i := sort.Search(len(f), func(i int) bool { return bytes.Compare(f[i].r.Lower, key) > 0 }) - 1
	if i < 0 || !f[i].r.Upper.After(key) {
		return 0, false
	}
	return f[i].prio, true
}

// Deletions are the range deletions of a memtable that a read at one number
// sees, cut into pieces that do not overlap, in the order of their keys.
// Each piece has the largest number of the range deletions that hold its
// keys. Together, the pieces hold the keys that the range deletions hold.
// The slices of the pieces point into the memtable, and must not be changed.
type Deletions struct {
	f fragments
}

// Covering returns the largest number of the range deletions that hold key.
// ok is false when none holds it.
func (d *Deletions) Covering(key []byte) (seq uint64, ok bool) { return d.f.covering(key) }

// Len returns the number of the pieces.
func (d *Deletions) Len() int { return len(d.f) }

// At returns the range of the piece i and its number.
func (d *Deletions) At(i int) (r base.Range, seq uint64) { return d.f[i].r, d.f[i].prio }
