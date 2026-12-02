package engine

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/memtable"
	"github.com/osmiadb/osmia/internal/vfs"
)

// boundFixed returns the fixed values of the release build, with a memtable
// that a test fills only when it means to, and a merge of level 0 at two
// runs.
func boundFixed() base.Fixed {
	f := base.LoadFixed(base.NoMemoryLimit)
	f.MemtableSize = 1 << 30
	f.Level0RunsMax = 4
	f.Level0MergeRuns = 2
	return f
}

// pairKey returns the key i of pairs of keys of base.MaxKeySize bytes: the
// two keys of a pair share all but their last byte, and the pairs differ in
// their first bytes.
func pairKey(i int) []byte {
	k := []byte{byte(i >> 9), byte(i >> 1)}
	k = append(k, bytes.Repeat([]byte{'p'}, base.MaxKeySize-3)...)
	return append(k, byte(i&1))
}

// sharedKey returns the key i of keys of base.MaxKeySize bytes that share
// all but their last byte.
func sharedKey(i int) []byte {
	return append(bytes.Repeat([]byte{'p'}, base.MaxKeySize-1), byte(i))
}

// runKey returns the key i of the run j of keys that share a prefix of p
// bytes, and shortKey the key that comes just before the run j and shares
// little with it.
func runKey(j, p, i int) []byte {
	k := append(shortKey(j), bytes.Repeat([]byte{'z'}, p)...)
	return append(k, byte(i>>8), byte(i))
}

func shortKey(j int) []byte { return []byte{'q', byte(j >> 8), byte(j)} }

// writeKeys writes the keys with values of size bytes in batches of 16, and
// returns the sum of their raw bytes.
func writeKeys(t *testing.T, e *Engine, keys [][]byte, size int) uint64 {
	t.Helper()
	raw := uint64(0)
	for len(keys) > 0 {
		n := min(16, len(keys))
		var ops []memtable.Op
		for _, k := range keys[:n] {
			ops = append(ops, memtable.Set(k, bytes.Repeat([]byte{'v'}, size)))
			raw += e.fixed.RawBytes(len(k), base.KindValue, size)
		}
		if err := e.Write(ops, nil); err != nil {
			t.Fatal(err)
		}
		keys = keys[n:]
	}
	return raw
}

// stepWithin runs the next step, which must be of the kind k, and fails the
// test unless the step read the input of raw bytes and items that the test
// expects, and wrote at most its bound: the raw bytes of its input,
// itemOverhead for each item, and fileOverhead for each file that it wrote,
// and at most the bytes that it may write.
func stepWithin(t *testing.T, e *Engine, k StepKind, raw, items uint64) Result {
	t.Helper()
	r, err := e.StepIfRoom()
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != k || !r.Ran() {
		t.Fatalf("the step is %+v, want a %s", r, k)
	}
	if r.Raw != raw || r.Items != items {
		t.Errorf("the %s counts an input of %d items of %d raw bytes, want %d items of %d raw bytes", k, r.Items, r.Raw, items, raw)
	}
	bound := e.boundFor(boundInput{raw: r.Raw, items: r.Items}, uint64(r.Files))
	if r.Written > bound || r.Written > uint64(r.MayWrite) {
		t.Errorf("the %s of %d items of %d raw bytes wrote %d bytes in %d files, more than its bound %d or the %d bytes that it may write", k, r.Items, r.Raw, r.Written, r.Files, bound, r.MayWrite)
	}
	return r
}

// flushKeys writes the keys and flushes them, and checks the flush against
// its bound.
func flushKeys(t *testing.T, e *Engine, keys [][]byte, size int) uint64 {
	t.Helper()
	raw := writeKeys(t, e, keys, size)
	if err := e.Freeze(); err != nil {
		t.Fatal(err)
	}
	stepWithin(t, e, StepFlush, raw, uint64(len(keys)))
	return raw
}

// TestAFlushOfLongKeysThatShareAllButTheirLastByteHoldsTheBound flushes 256
// keys of 4 KiB that share all but their last byte, with empty values and
// with values of 4 KiB. The flush writes at most its bound (SE-11). Before
// a data block paid for its separator, the index had a separator of a whole
// key for each key, and the flush wrote about twice the raw bytes.
func TestAFlushOfLongKeysThatShareAllButTheirLastByteHoldsTheBound(t *testing.T) {
	for _, size := range []int{0, 4 << 10} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			e := mustOpen(t, options(vfs.NewMem(), boundFixed(), nil))
			var keys [][]byte
			for i := range 256 {
				keys = append(keys, sharedKey(i))
			}
			flushKeys(t, e, keys, size)
		})
	}
}

// mergeOf flushes the keys a into one run of level 0 and the keys b into
// another, and checks the merge of level 0 of the two runs against its
// bound: its input is the items of both runs.
func mergeOf(t *testing.T, a, b [][]byte, size int) {
	t.Helper()
	e := mustOpen(t, options(vfs.NewMem(), boundFixed(), nil))
	raw := flushKeys(t, e, a, size) + flushKeys(t, e, b, size)
	r := stepWithin(t, e, StepMergeLevel0, raw, uint64(len(a)+len(b)))
	t.Logf("the merge of %d items of %d raw bytes read %d bytes and wrote %d bytes, with a bound of %d bytes", r.Items, r.Raw, r.Read, r.Written, r.MayWrite)
}

// TestAMergeOfPairsOfLongKeysHoldsTheBound flushes the first key of each
// pair of keys of 4 KiB into one run of level 0, and the second key into
// another. In each run, the neighbours differ in their first bytes. The
// merge of level 0 puts the two keys of each pair next to each other, and
// writes at most its bound (SE-11). Before a data block paid for its
// separator, the merge had a separator of a whole key for each pair, and
// wrote about 1.5 times the bytes that it read.
func TestAMergeOfPairsOfLongKeysHoldsTheBound(t *testing.T) {
	for _, size := range []int{0, 4 << 10} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			var a, b [][]byte
			for i := range 1000 {
				if i%2 == 0 {
					a = append(a, pairKey(i))
				} else {
					b = append(b, pairKey(i))
				}
			}
			mergeOf(t, a, b, size)
		})
	}
}

// TestAMergeThatLosesTheSharedPrefixOfItsInputHoldsTheBound flushes runs of
// keys that share a prefix of p bytes into one run of level 0, and one short
// key before each run into another. In the first run of level 0, a data
// block holds the shared prefix once. The merge puts each short key into a
// block with the keys of its run, so the block holds the keys almost whole,
// and the merge writes several times the bytes that it read. It writes at
// most its bound, which counts the raw bytes of the items (SE-11).
func TestAMergeThatLosesTheSharedPrefixOfItsInputHoldsTheBound(t *testing.T) {
	for _, c := range []struct{ p, n int }{{700, 5}, {200, 10}, {1000, 20}} {
		t.Run(fmt.Sprintf("%d keys of a prefix of %d bytes", c.n, c.p), func(t *testing.T) {
			var runs, shorts [][]byte
			for j := range 30 {
				shorts = append(shorts, shortKey(j))
				for i := range c.n {
					runs = append(runs, runKey(j, c.p, i))
				}
			}
			mergeOf(t, runs, shorts, 0)
		})
	}
}
