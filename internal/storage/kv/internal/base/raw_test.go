package base

import "testing"

func TestRawBytesCountTheKeyAndTheValueAndTheCostOfAValueFile(t *testing.T) {
	f := Fixed{LargeValueThreshold: 100, ValueChunkSize: 64}
	cases := []struct {
		name       string
		key, value int
		kind       Kind
		want       uint64
	}{
		{"a delete mark", 7, 0, KindDelete, 7},
		{"a reference", 7, 0, KindValueRef, 7 + ValueRefSize},
		{"an empty value", 7, 0, KindValue, 7},
		{"a value below the threshold", 7, 99, KindValue, 7 + 99},
		{"a value at the threshold: the key twice and 2 chunks", 7, 100, KindValue, 2*7 + 100 + 2*4},
		{"a large value of whole chunks", 7, 128, KindValue, 2*7 + 128 + 2*4},
		{"a large value with a part of a chunk", 7, 129, KindValue, 2*7 + 129 + 3*4},
	}
	for _, c := range cases {
		if got := f.RawBytes(c.key, c.kind, c.value); got != c.want {
			t.Errorf("%s: RawBytes(%d, %v, %d) = %d, want %d", c.name, c.key, c.kind, c.value, got, c.want)
		}
	}
}
