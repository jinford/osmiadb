package kv_test

import (
	"testing"
	"testing/synctest"

	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/vfs"
)

// TestTheDeletedRangesThatWaitHaveALimit deletes more ranges than the limit
// while a View from before them is open. At the limit, each range waits.
// The list of the ranges that wait does not grow past the limit: a delete
// past it joins the last range. When
// the View closes, the compactions free the space of every deleted range, no
// file holds a value of a deleted key, and the keys between the joined
// ranges stay.
func TestTheDeletedRangesThatWaitHaveALimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fsys := vfs.NewMem()
		s := open(t, fsys)
		full := fillTables(t, s, fsys)
		before := view(t, s)
		var keys [][]byte
		for i := range kv.MaxDeletedRanges + 10 {
			if i == kv.MaxDeletedRanges {
				synctest.Wait()
				if got := s.WaitingRanges(); got != kv.MaxDeletedRanges {
					t.Errorf("after %d deletes, %d ranges wait for their compaction, want each of them", i, got)
				}
			}
			f, b, k := i%tableFiles, i/tableFiles%tableBatches, i/(tableFiles*tableBatches)
			key := tableKey(f, b, k)
			var del kv.Batch
			del.DeleteRange(key, append(key, 0))
			write(t, s, &del)
			keys = append(keys, key)
		}
		synctest.Wait()
		if got := s.WaitingRanges(); got != kv.MaxDeletedRanges {
			t.Errorf("%d ranges wait for their compaction, want the limit %d", got, kv.MaxDeletedRanges)
		}
		if err := before.Close(); err != nil {
			t.Fatalf("Close of the View: %v", err)
		}
		synctest.Wait()
		if got := s.WaitingRanges(); got != 0 {
			t.Errorf("%d ranges wait for their compaction after the View closed, want 0", got)
		}
		if names := filesHolding(t, fsys, keys); len(names) > 0 {
			t.Errorf("the files %v hold values of the deleted keys", names)
		}
		total := tableFiles * tableBatches * tableKeys
		if got, want := count(t, s), total-len(keys); got != want {
			t.Errorf("the Store has %d keys after the compactions, want %d", got, want)
		}
		r := deletedRange{kept: 1 - float64(len(keys))/float64(total)}
		if got, limit := used(t, fsys), r.spaceAfter(full); got > limit {
			t.Errorf("the files use %d bytes of %d after the compactions, want at most %d", got, full, limit)
		}
	})
}

// TestADeleteOfAnEmptyRangeNeedsNoCompaction deletes a range whose lower
// bound is its upper bound. It deletes no key, so the Store starts no
// compaction for it, and the Store keeps working.
func TestADeleteOfAnEmptyRangeNeedsNoCompaction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := open(t, vfs.NewMem())
		var b kv.Batch
		b.Set([]byte("b"), []byte("1"))
		b.DeleteRange([]byte("b"), []byte("b"))
		write(t, s, &b)
		synctest.Wait()
		if got := s.WaitingRanges(); got != 0 {
			t.Errorf("%d ranges wait for their compaction, want 0", got)
		}
		checkGet(t, s, "b", ptr("1"))
	})
}
