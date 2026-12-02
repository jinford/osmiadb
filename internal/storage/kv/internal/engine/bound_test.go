package engine

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/memtable"
	"github.com/osmiadb/osmia/internal/vfs"
)

// maxKey is the largest key that the Table / State layer writes.
const maxKey = 4 << 10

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

// pairKey returns the key i of pairs of keys of maxKey bytes: the two keys of
// a pair share all but their last byte, and the pairs differ in their first
// bytes.
func pairKey(i int) []byte {
	k := []byte{byte(i >> 9), byte(i >> 1)}
	k = append(k, bytes.Repeat([]byte{'p'}, maxKey-3)...)
	return append(k, byte(i&1))
}

// sharedKey returns the key i of keys of maxKey bytes that share all but
// their last byte.
func sharedKey(i int) []byte {
	return append(bytes.Repeat([]byte{'p'}, maxKey-1), byte(i))
}

// writeKeys writes the keys with values of size bytes in batches of 16.
func writeKeys(t *testing.T, e *Engine, keys [][]byte, size int) {
	t.Helper()
	for len(keys) > 0 {
		n := min(16, len(keys))
		var ops []memtable.Op
		for _, k := range keys[:n] {
			ops = append(ops, memtable.Set(k, bytes.Repeat([]byte{'v'}, size)))
		}
		if err := e.Write(ops, nil); err != nil {
			t.Fatal(err)
		}
		keys = keys[n:]
	}
}

// flushOf freezes the memtable and runs the flush. It returns the result and
// the memory of the memtable, which is the input of the flush.
func flushOf(t *testing.T, e *Engine) (Result, int64) {
	t.Helper()
	st, err := e.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Freeze(); err != nil {
		t.Fatal(err)
	}
	r, err := e.StepIfRoom()
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != StepFlush || !r.Ran() {
		t.Fatalf("the step is %+v, want a flush", r)
	}
	return r, st.MemtableBytes
}

// TestAFlushOfLongKeysThatShareAllButTheirLastByteHoldsTheBound flushes 256
// keys of 4 KiB that share all but their last byte, with empty values and
// with values of 4 KiB. The flush writes at most the memory of its memtable
// and OutputFileOverhead for each file that it wrote (SE-11).
func TestAFlushOfLongKeysThatShareAllButTheirLastByteHoldsTheBound(t *testing.T) {
	for _, size := range []int{0, 4 << 10} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			f := boundFixed()
			e := mustOpen(t, options(vfs.NewMem(), f, nil))
			var keys [][]byte
			for i := range 256 {
				keys = append(keys, sharedKey(i))
			}
			writeKeys(t, e, keys, size)
			r, in := flushOf(t, e)
			if limit := uint64(in) + uint64(r.Files)*uint64(f.OutputFileOverhead); r.Written > limit {
				t.Errorf("the flush of a memtable of %d bytes wrote %d bytes in %d files, more than %d", in, r.Written, r.Files, limit)
			}
		})
	}
}

// TestAMergeOfPairsOfLongKeysHoldsTheBound flushes the first key of each
// pair of keys of 4 KiB into one run of level 0, and the second key into
// another. In each run, the neighbours differ in their first bytes. The
// merge of level 0 puts the two keys of each pair next to each other, and
// writes at most the bytes of the files that it read and OutputFileOverhead
// for each file that it wrote (SE-11).
func TestAMergeOfPairsOfLongKeysHoldsTheBound(t *testing.T) {
	for _, size := range []int{0, 4 << 10} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			f := boundFixed()
			e := mustOpen(t, options(vfs.NewMem(), f, nil))
			for half := range 2 {
				var keys [][]byte
				for i := half; i < 1000; i += 2 {
					keys = append(keys, pairKey(i))
				}
				writeKeys(t, e, keys, size)
				flushOf(t, e)
			}
			r, err := e.StepIfRoom()
			if err != nil {
				t.Fatal(err)
			}
			if r.Kind != StepMergeLevel0 || !r.Ran() || r.Read == 0 {
				t.Fatalf("the step is %+v, want a merge of level 0 that read its runs", r)
			}
			if limit := r.Read + uint64(r.Files)*uint64(f.OutputFileOverhead); r.Written > limit {
				t.Errorf("the merge of level 0 read %d bytes and wrote %d bytes in %d files, more than %d", r.Read, r.Written, r.Files, limit)
			}
		})
	}
}
