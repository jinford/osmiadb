package datafile

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/block"
)

// maxKey is the largest key that the Table / State layer writes.
const maxKey = 4 << 10

// nodeBytes is the least memory of a memtable for one item besides its key
// and its value: a node of the skip list with one link.
const nodeBytes = 48

// leastMemory returns the least memory of a memtable that holds the items.
func leastMemory(items []base.Item) int64 {
	n := int64(0)
	for _, it := range items {
		n += nodeBytes + int64(len(it.Key)+len(it.Value))
	}
	return n
}

// longKey returns a key of maxKey bytes: head, then the byte 'p', and then
// tail.
func longKey(head, tail []byte) []byte {
	k := append([]byte(nil), head...)
	k = append(k, bytes.Repeat([]byte{'p'}, maxKey-len(head)-len(tail))...)
	return append(k, tail...)
}

// longPrefixCase is a list of items of keys of maxKey bytes whose
// neighbours share long prefixes.
type longPrefixCase struct {
	name  string
	items []base.Item
}

// longPrefixCases returns the cases with empty values, and with values of
// 4 KiB, so that each key fills a data block of the fixed values:
//
//   - keys that share all but their last byte with their neighbours;
//   - keys that share all but their last 2 bytes;
//   - pairs of keys that share all but their last byte, while the pairs
//     differ in their first bytes.
func longPrefixCases() []longPrefixCase {
	shapes := []struct {
		name string
		n    int
		key  func(i int) []byte
	}{
		{"keys that share all but their last byte", 256, func(i int) []byte { return longKey(nil, []byte{byte(i)}) }},
		{"keys that share all but their last 2 bytes", 1000, func(i int) []byte { return longKey(nil, []byte{byte(i >> 8), byte(i)}) }},
		{"pairs that share all but their last byte", 1000, func(i int) []byte {
			return longKey([]byte{byte(i >> 9), byte(i >> 1)}, []byte{byte(i & 1)})
		}},
	}
	var out []longPrefixCase
	for _, s := range shapes {
		for _, size := range []int{0, 4 << 10} {
			var items []base.Item
			for i := range s.n {
				items = append(items, base.Item{Key: s.key(i), Kind: base.KindValue, Value: bytes.Repeat([]byte{'v'}, size)})
			}
			out = append(out, longPrefixCase{fmt.Sprintf("%s, values of %d bytes", s.name, size), items})
		}
	}
	return out
}

// releaseOptions are the options of a writer with the fixed values of the
// release build.
func releaseOptions() Options {
	return Options{Version: FormatVersion1, Fixed: base.LoadFixed(base.NoMemoryLimit), Group: firstByte, Generation: 1}
}

// TestAFileOfLongSharedPrefixesHoldsTheBoundOfAFlush writes each case into
// one data file, as a flush does. The file has at most the least memory of a
// memtable that holds the items, and OutputFileOverhead (SE-11). With a
// separator of up to a whole key for each key, the file had about 1.5 or 2
// times that memory.
func TestAFileOfLongSharedPrefixesHoldsTheBoundOfAFlush(t *testing.T) {
	opts := releaseOptions()
	for _, c := range longPrefixCases() {
		w := write(t, c.items, opts)
		limit := leastMemory(c.items) + opts.Fixed.OutputFileOverhead
		if size := int64(len(w.bytes)); size > limit {
			t.Errorf("with %s, a data file of %d items has %d bytes, more than the least memory of a memtable of them and OutputFileOverhead, %d", c.name, len(c.items), size, limit)
		}
		checkFile(t, w, c.items, opts.Fixed.DataBlockSizeTarget)
	}
}

// TestAMergeOfLongSharedPrefixesHoldsTheBound splits the items of each case
// into two files, the even items and the odd items, as two runs of a level,
// and writes all the items into one file, as a merge does. The merged file
// has at most the bytes of the two files and OutputFileOverhead (SE-11). In
// each of the two files, the pairs differ in their first bytes, so their
// separators are short; in the merged file, the two keys of a pair are
// neighbours.
func TestAMergeOfLongSharedPrefixesHoldsTheBound(t *testing.T) {
	opts := releaseOptions()
	for _, c := range longPrefixCases() {
		var even, odd []base.Item
		for i, it := range c.items {
			if i%2 == 0 {
				even = append(even, it)
			} else {
				odd = append(odd, it)
			}
		}
		in := int64(len(write(t, even, opts).bytes) + len(write(t, odd, opts).bytes))
		w := write(t, c.items, opts)
		if size, limit := int64(len(w.bytes)), in+opts.Fixed.OutputFileOverhead; size > limit {
			t.Errorf("with %s, the merge of two files of %d bytes has %d bytes, more than %d", c.name, in, size, limit)
		}
	}
}

// checkFile opens the file w, checks its reads against items, and checks its
// cuts.
func checkFile(t *testing.T, w written, items []base.Item, target int64) {
	t.Helper()
	r := mustOpen(t, w)
	for _, check := range readChecks(items, rand.New(rand.NewPCG(5, 5))) {
		if err := check(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkCuts(r, target); err != nil {
		t.Fatal(err)
	}
}

// prefixLen returns the length of the prefix that the keys of a block share:
// the whole key of one key, and the common prefix of the first and the last
// of more.
func prefixLen(first, last []byte, n int) int {
	if n == 1 {
		return len(first)
	}
	p := 0
	for p < len(first) && p < len(last) && first[p] == last[p] {
		p++
	}
	return p
}

// checkCuts returns an error unless the blocks of r end as the writer ends
// them. Each data block but the last pays for its separator: the separator
// has at most freeSeparator bytes more than the bytes that the shared prefix
// of the block saves. Each index block of three handles or more has at most
// target bytes after the prefix that its separators share.
func checkCuts(r *Reader, target int64) error {
	type dataBlock struct {
		sep     []byte
		n, save int
	}
	var blocks []dataBlock
	var errs []error
	var walk func(x block.Index, size uint32, level uint32)
	walk = func(x block.Index, size uint32, level uint32) {
		n := x.Len()
		first, last := x.AppendSeparator(nil, 0), x.AppendSeparator(nil, n-1)
		if after := int64(size) - int64(prefixLen(first, last, n)); n >= 3 && after > target {
			errs = append(errs, fmt.Errorf("an index block of %d handles at the level %d has %d bytes after its prefix, more than the target %d", n, level, after, target))
		}
		for i := range n {
			h := x.Handle(i)
			blk, err := r.read(h, uint64(r.f.Size()))
			if err != nil {
				errs = append(errs, err)
				return
			}
			if level == r.tail.Height {
				d, err := block.DecodeData(blk.Bytes())
				if err != nil {
					errs = append(errs, err)
					return
				}
				k := d.Len()
				p := prefixLen(d.AppendKey(nil, 0), d.AppendKey(nil, k-1), k)
				blocks = append(blocks, dataBlock{sep: x.AppendSeparator(nil, i), n: k, save: (k - 1) * p})
			} else {
				child, err := block.DecodeIndex(blk.Bytes())
				if err != nil {
					errs = append(errs, err)
					return
				}
				walk(child, h.Size, level+1)
			}
			blk.Release()
		}
	}
	walk(r.root, r.tail.Root.Size, 1)
	for i, b := range blocks[:len(blocks)-1] {
		if len(b.sep) > freeSeparator+b.save {
			errs = append(errs, fmt.Errorf("the data block %d of %d items ends at a separator of %d bytes, and its prefix saves %d bytes", i, b.n, len(b.sep), b.save))
		}
	}
	return errors.Join(errs...)
}

// TestTheCheckOfTheCutsFindsALongSeparatorAndAFullIndexBlock assembles two
// files by hand. In the first, each key of a pair is alone in its block, so
// the block of the first key ends at a separator of a whole key. In the
// second, an index block of three handles has more than the target after its
// prefix. The check of the cuts reports each.
func TestTheCheckOfTheCutsFindsALongSeparatorAndAFullIndexBlock(t *testing.T) {
	a0, a1 := longKey([]byte("a"), []byte{0}), longKey([]byte("a"), []byte{1})
	b0 := longKey([]byte("b"), []byte{0})
	w := assemble(t, leaf([]string{string(a0), "b", string(b0)}, items(string(a0)), items(string(a1)), items(string(b0))), props(3, string(a0), string(b0)))
	err := checkCuts(mustOpen(t, w), 1<<20)
	if err == nil || !strings.Contains(err.Error(), "data block 0 of 1 items ends at a separator of 4096 bytes") {
		t.Errorf("the check of a data block that ends at a separator of a whole key reports %v", err)
	}
	t.Logf("the check reports: %v", err)

	long := func(c string) string { return c + strings.Repeat("x", 40) }
	w = assemble(t, leaf([]string{long("a"), long("b"), "c"}, items("a"), items("b"), items("c")), props(3, "a", "c"))
	err = checkCuts(mustOpen(t, w), 96)
	if err == nil || !strings.Contains(err.Error(), "an index block of 3 handles") {
		t.Errorf("the check of an index block of three handles with more than the target after its prefix reports %v", err)
	}
	t.Logf("the check reports: %v", err)
}

// TestTheWriterCutsAsItsRules writes random items with small blocks, keys of
// random lengths that share prefixes, and long keys, and checks the cuts.
func TestTheWriterCutsAsItsRules(t *testing.T) {
	rng := rand.New(rand.NewPCG(21, 22))
	opts := testOptions()
	for range 20 {
		var its []base.Item
		for _, it := range randomItems(rng, 200) {
			if rng.IntN(4) == 0 {
				it.Key = append(it.Key, bytes.Repeat([]byte{'k'}, 64+rng.IntN(200))...)
			}
			its = append(its, it)
		}
		its = sortedUnique(its)
		checkFile(t, write(t, its, opts), its, opts.Fixed.DataBlockSizeTarget)
	}
}

// sortedUnique returns the items in the order of their keys, with the first
// item of each key.
func sortedUnique(its []base.Item) []base.Item {
	slices.SortStableFunc(its, func(a, b base.Item) int { return bytes.Compare(a.Key, b.Key) })
	return slices.CompactFunc(its, func(a, b base.Item) bool { return bytes.Equal(a.Key, b.Key) })
}
