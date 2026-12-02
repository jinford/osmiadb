package memtable

import (
	"bytes"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// TestTheMemtableCountsItsWritesAndTheirRawBytes inserts batches with a key
// written twice in one batch, a delete, a large value, a range deletion, and
// a key written again in a later batch. The memtable counts each write that
// remains of each batch, and the sum of their raw bytes. A range deletion is
// not a write.
func TestTheMemtableCountsItsWritesAndTheirRawBytes(t *testing.T) {
	f := base.LoadFixed(base.NoMemoryLimit)
	m := New(f)
	large := bytes.Repeat([]byte{'v'}, int(f.LargeValueThreshold))
	mustInsert(t, m, 1, Set(key("a"), key("1")), Set(key("a"), key("22")), Delete(key("bb")), Set(key("c"), large), DeleteRange(rng("x", "y")))
	mustInsert(t, m, 2, Set(key("a"), key("333")))
	want := f.RawBytes(1, base.KindValue, 2) + f.RawBytes(2, base.KindDelete, 0) + f.RawBytes(1, base.KindValue, len(large)) + f.RawBytes(1, base.KindValue, 3)
	if m.Writes() != 4 || m.RawBytes() != want {
		t.Errorf("the memtable counts %d writes of %d raw bytes, want 4 writes of %d raw bytes", m.Writes(), m.RawBytes(), want)
	}
	if empty := New(f); empty.Writes() != 0 || empty.RawBytes() != 0 {
		t.Errorf("an empty memtable counts %d writes of %d raw bytes", empty.Writes(), empty.RawBytes())
	}
}
