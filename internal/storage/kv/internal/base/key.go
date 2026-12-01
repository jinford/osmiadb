package base

import "bytes"

// Compare returns -1, 0, or 1 when the key a is before, the same as, or
// after the key b.
func Compare(a, b []byte) int { return bytes.Compare(a, b) }

// KeyAfter returns the key right after key: key with one 0 byte added at its
// end. No key is after key and before KeyAfter(key). The result is a new
// slice.
func KeyAfter(key []byte) []byte {
	out := make([]byte, len(key)+1)
	copy(out, key)
	return out
}

// Upper is the upper bound of a Range: a key, or no upper bound. No upper
// bound is after every key. The zero Upper is the key "", which is before
// every key.
type Upper struct {
	key  []byte
	none bool
}

// UpperAt returns the upper bound at key. The Upper keeps key, so the caller
// must not change it.
func UpperAt(key []byte) Upper { return Upper{key: key} }

// NoUpper returns no upper bound, which is after every key.
func NoUpper() Upper { return Upper{none: true} }

// Key returns the key of the bound. ok is false when there is no upper
// bound.
func (u Upper) Key() (key []byte, ok bool) { return u.key, !u.none }

// IsNone reports whether u is no upper bound.
func (u Upper) IsNone() bool { return u.none }

// After reports whether the bound is after key, so that a range with the
// bound can hold key.
func (u Upper) After(key []byte) bool { return u.none || bytes.Compare(key, u.key) < 0 }

// CompareUpper returns -1, 0, or 1 when the bound a is before, the same as,
// or after the bound b.
func CompareUpper(a, b Upper) int {
	switch {
	case a.none && b.none:
		return 0
	case a.none:
		return 1
	case b.none:
		return -1
	}
	return bytes.Compare(a.key, b.key)
}

// Range is the keys from Lower, included, up to Upper, excluded.
type Range struct {
	Lower []byte
	Upper Upper
}

// RangeOf returns the range of a new data file whose smallest key is
// smallest and whose largest key is largest: from smallest to the key right
// after largest.
func RangeOf(smallest, largest []byte) Range {
	return Range{Lower: smallest, Upper: UpperAt(KeyAfter(largest))}
}

// IsEmpty reports whether r holds no key: its lower bound is not before its
// upper bound.
func (r Range) IsEmpty() bool { return !r.Upper.After(r.Lower) }

// Contains reports whether r holds key.
func (r Range) Contains(key []byte) bool {
	return bytes.Compare(key, r.Lower) >= 0 && r.Upper.After(key)
}

// Overlaps reports whether r and o hold a key in common.
func (r Range) Overlaps(o Range) bool {
	if r.IsEmpty() || o.IsEmpty() {
		return false
	}
	return r.Upper.After(o.Lower) && o.Upper.After(r.Lower)
}

// Covers reports whether r holds every key that o holds. Every range covers
// an empty range.
func (r Range) Covers(o Range) bool {
	if o.IsEmpty() {
		return true
	}
	return bytes.Compare(o.Lower, r.Lower) >= 0 && CompareUpper(o.Upper, r.Upper) <= 0
}

// Slice is a data file and the range of its keys that a run shows.
type Slice struct {
	File  FileName
	Range Range
}
