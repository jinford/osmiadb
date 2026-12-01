//go:build osmiatest

package memtable

import "testing"

func TestAGetReturnsTheNodeThatItComparedWhenInsertAddsANewerOneAfterTheComparison(t *testing.T) {
	m := New(modelFixed())
	mustInsert(t, m, 1, Set(key("a"), key("1")))
	// The get loads one link at each level, down to the level 0. After the
	// last load, the batch 2 adds a newer node of a right after the head.
	levels, loads := int(m.height.Load()), 0
	onLinkLoaded = func() {
		if loads++; loads == levels {
			mustInsert(t, m, 2, Set(key("a"), key("2")))
		}
	}
	t.Cleanup(func() { onLinkLoaded = nil })
	checkGet(t, m, "a", 1, Written, "1")
	if loads < levels || m.Last() != 2 {
		t.Fatalf("the get loaded %d links of %d levels, and Last is %d: the batch 2 did not go in during the get", loads, levels, m.Last())
	}
}
