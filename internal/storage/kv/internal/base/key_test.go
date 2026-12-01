package base

import (
	"bytes"
	"testing"
)

// keys returns every key of at most two bytes from the bytes 0, 1, and 2,
// in order. Ranges over these keys reach every case of the comparisons.
func keys() [][]byte {
	out := [][]byte{{}}
	for _, a := range []byte{0, 1, 2} {
		out = append(out, []byte{a})
		for _, b := range []byte{0, 1, 2} {
			out = append(out, []byte{a, b})
		}
	}
	return out
}

// uppers returns an upper bound at each key, and no upper bound.
func uppers() []Upper {
	var out []Upper
	for _, k := range keys() {
		out = append(out, UpperAt(k))
	}
	return append(out, NoUpper())
}

// ranges returns every range of keys and uppers.
func ranges() []Range {
	var out []Range
	for _, l := range keys() {
		for _, u := range uppers() {
			out = append(out, Range{Lower: l, Upper: u})
		}
	}
	return out
}

// model reports whether r holds key, from the definition of a range.
func model(r Range, key []byte) bool {
	if bytes.Compare(key, r.Lower) < 0 {
		return false
	}
	u, ok := r.Upper.Key()
	return !ok || bytes.Compare(key, u) < 0
}

// probes are the keys that tell the ranges apart: every key, and the keys
// with three bytes, which no bound has.
func probes() [][]byte {
	out := keys()
	for _, k := range keys() {
		out = append(out, append(bytes.Clone(k), 0, 0, 0), append(bytes.Clone(k), 255))
	}
	return out
}

func TestARangeHoldsTheKeysFromItsLowerBoundUpToItsUpperBound(t *testing.T) {
	for _, r := range ranges() {
		empty := true
		for _, k := range probes() {
			if got, want := r.Contains(k), model(r, k); got != want {
				t.Fatalf("[%x, %v).Contains(%x) = %t, want %t", r.Lower, r.Upper, k, got, want)
			}
			if model(r, k) {
				empty = false
			}
		}
		if r.IsEmpty() != empty {
			t.Fatalf("[%x, %v).IsEmpty() = %t, want %t", r.Lower, r.Upper, r.IsEmpty(), empty)
		}
	}
}

func TestOverlapsAndCoversAgreeWithTheKeysOfTheRanges(t *testing.T) {
	for _, a := range ranges() {
		for _, b := range ranges() {
			overlap, covers := false, true
			for _, k := range probes() {
				if model(a, k) && model(b, k) {
					overlap = true
				}
				if model(b, k) && !model(a, k) {
					covers = false
				}
			}
			if got := a.Overlaps(b); got != overlap {
				t.Fatalf("[%x, %v).Overlaps([%x, %v)) = %t, want %t", a.Lower, a.Upper, b.Lower, b.Upper, got, overlap)
			}
			if got := a.Covers(b); got != covers {
				t.Fatalf("[%x, %v).Covers([%x, %v)) = %t, want %t", a.Lower, a.Upper, b.Lower, b.Upper, got, covers)
			}
		}
	}
}

func TestNoUpperBoundIsAfterEveryKey(t *testing.T) {
	for _, k := range probes() {
		if !NoUpper().After(k) {
			t.Errorf("no upper bound is not after %x", k)
		}
		if CompareUpper(NoUpper(), UpperAt(k)) != 1 || CompareUpper(UpperAt(k), NoUpper()) != -1 {
			t.Errorf("no upper bound does not compare after the bound at %x", k)
		}
	}
	if CompareUpper(NoUpper(), NoUpper()) != 0 {
		t.Errorf("no upper bound does not compare equal to itself")
	}
	if _, ok := NoUpper().Key(); ok || !NoUpper().IsNone() {
		t.Errorf("no upper bound has a key")
	}
	if k, ok := UpperAt([]byte("a")).Key(); !ok || string(k) != "a" || UpperAt(nil).IsNone() {
		t.Errorf("the bound at a has the key %q, %t", k, ok)
	}
}

func TestTheZeroRangeIsEmpty(t *testing.T) {
	if !(Range{}).IsEmpty() {
		t.Errorf("the zero range is not empty")
	}
}

func TestNoKeyIsBetweenAKeyAndTheKeyAfterIt(t *testing.T) {
	for _, k := range probes() {
		after := KeyAfter(k)
		if Compare(k, after) >= 0 {
			t.Fatalf("KeyAfter(%x) = %x is not after it", k, after)
		}
		for _, p := range probes() {
			if Compare(p, k) > 0 && Compare(p, after) < 0 {
				t.Fatalf("%x is between %x and KeyAfter of it, %x", p, k, after)
			}
		}
	}
	k := []byte("ab")
	after := KeyAfter(k[:1])
	if string(k) != "ab" || string(after) != "a\x00" {
		t.Errorf("KeyAfter changed its input, or gave %q", after)
	}
}

func TestTheRangeOfANewDataFileHoldsItsKeysAndNoOther(t *testing.T) {
	r := RangeOf([]byte("b"), []byte("d"))
	for k, want := range map[string]bool{"a": false, "b": true, "c": true, "d": true, "d\x00": false, "e": false} {
		if r.Contains([]byte(k)) != want {
			t.Errorf("RangeOf(b, d).Contains(%q) = %t, want %t", k, !want, want)
		}
	}
}
