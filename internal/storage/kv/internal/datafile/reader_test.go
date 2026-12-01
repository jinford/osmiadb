package datafile

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
)

// mapCache is a Cache in a map, which records its calls.
type mapCache struct {
	blocks     map[string][]byte
	gets, hits int
}

func newMapCache() *mapCache { return &mapCache{blocks: map[string][]byte{}} }

func cacheKey(file base.FileName, offset uint64) string { return fmt.Sprintf("%s@%d", file, offset) }

func (c *mapCache) Get(dst []byte, file base.FileName, offset uint64) ([]byte, bool) {
	c.gets++
	b, ok := c.blocks[cacheKey(file, offset)]
	if ok {
		c.hits++
	}
	return append(dst, b...), ok
}

func (c *mapCache) Add(file base.FileName, offset uint64, body []byte) {
	c.blocks[cacheKey(file, offset)] = slices.Clone(body)
}

// openOn writes items on fsys, and opens the file with the cache.
func openOn(t *testing.T, fsys *opFS, items []base.Item, opts Options, cache Cache) (*Reader, *disk.FS) {
	t.Helper()
	res, _, err := writeOn(fsys, items, opts)
	if err != nil {
		t.Fatal(err)
	}
	d := disk.New(fsys, nil)
	f, err := d.Open(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	r, err := Open(d, f, res.Name, res.TailChecksum, cache)
	if err != nil {
		t.Fatal(err)
	}
	return r, d
}

// reads returns the number of reads that fsys recorded.
func (f *opFS) reads() int {
	n := 0
	for _, op := range f.ops {
		if op == "read" {
			n++
		}
	}
	return n
}

func TestAReaderReadsABlockOnceThroughTheCache(t *testing.T) {
	items := randomItems(rand.New(rand.NewPCG(8, 8)), 100)
	fsys := newOpFS()
	cache := newMapCache()
	r, _ := openOn(t, fsys, items, testOptions(), cache)
	walk := func() {
		t.Helper()
		if err := checkWalk(r, items, base.Range{Upper: base.NoUpper()}, nil); err != nil {
			t.Fatal(err)
		}
	}
	before := fsys.reads()
	walk()
	first := fsys.reads() - before
	if first == 0 || len(cache.blocks) != first {
		t.Fatalf("the first walk read %d blocks and the cache holds %d, want the same number, more than 0", first, len(cache.blocks))
	}
	walk()
	if again := fsys.reads() - before - first; again != 0 || cache.hits != first {
		t.Fatalf("the second walk read %d blocks from the disk and hit the cache %d times, want 0 and %d", again, cache.hits, first)
	}
	for _, it := range items {
		if err := checkGet(r, items, it.Key); err != nil {
			t.Fatal(err)
		}
	}
	if fsys.reads()-before != first {
		t.Fatal("a get read a block from the disk after a walk put every block in the cache")
	}
}

func TestTheCacheGetsOnlyCheckedBlocks(t *testing.T) {
	items := randomItems(rand.New(rand.NewPCG(8, 8)), 60)
	w := write(t, items, testOptions())
	r := mustOpen(t, w)
	blocks := dataBlocks(t, r)
	data := slices.Clone(w.bytes)
	bad := blocks[len(blocks)/2]
	data[bad.Offset+uint64(bad.Size)/2] ^= 1
	cache := newMapCache()
	r, _, err := openBytes(t, data, w, cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkWalk(r, items, base.Range{Upper: base.NoUpper()}, nil); !isCorrupted(err) {
		t.Fatalf("the walk of a file with a changed block = %v, want corrupted data", err)
	}
	if _, ok := cache.blocks[cacheKey(w.res.Name, bad.Offset)]; ok || len(cache.blocks) == 0 {
		t.Fatalf("the cache holds %d blocks, and the changed block is among them: %t", len(cache.blocks), ok)
	}
}

func TestAGetOfAKeyThatTheFilterDoesNotHoldReadsNoBlock(t *testing.T) {
	var items []base.Item
	for i := range 200 {
		items = append(items, base.Item{Key: fmt.Appendf(nil, "k%05d", 2*i), Kind: base.KindValue, Value: []byte("v")})
	}
	for _, noFilter := range []bool{false, true} {
		t.Run(fmt.Sprintf("no filter %t", noFilter), func(t *testing.T) {
			fsys := newOpFS()
			opts := testOptions()
			opts.NoFilter = noFilter
			r, _ := openOn(t, fsys, items, opts, NoCache{})
			before := fsys.reads()
			// The last key is after the largest key, so 199 keys are in the
			// range of the file.
			missed := 0
			for i := range 199 {
				key := fmt.Appendf(nil, "k%05d", 2*i+1)
				n := fsys.reads()
				if err := checkGet(r, items, key); err != nil {
					t.Fatal(err)
				}
				if fsys.reads() > n {
					missed++
				}
			}
			// 10 bits for each key give about 1 percent of false positives.
			if !noFilter && missed > 10 {
				t.Fatalf("%d of 199 gets of keys that the file does not hold read a block, want 10 or fewer", missed)
			}
			if noFilter && missed != 199 {
				t.Fatalf("%d of 199 gets of keys in a file with no filter read a block, want all", missed)
			}
			for _, it := range items {
				if err := checkGet(r, items, it.Key); err != nil {
					t.Fatal(err)
				}
			}
			if fsys.reads() == before {
				t.Fatal("the gets read no block")
			}
		})
	}
}

func TestAGetOutsideTheKeysOfTheFileReadsNoBlock(t *testing.T) {
	items := []base.Item{
		{Key: []byte("b"), Kind: base.KindValue},
		{Key: []byte("d"), Kind: base.KindValue},
	}
	fsys := newOpFS()
	opts := testOptions()
	opts.NoFilter = true
	r, _ := openOn(t, fsys, items, opts, NoCache{})
	before := fsys.reads()
	for _, key := range []string{"", "a", "dd", "e"} {
		if err := checkGet(r, items, []byte(key)); err != nil {
			t.Fatal(err)
		}
	}
	if fsys.reads() != before {
		t.Fatal("a get of a key outside the keys of the file read a block")
	}
}

func TestAFailedReadIsCorruptedDataAndBreaksTheFS(t *testing.T) {
	items := randomItems(rand.New(rand.NewPCG(8, 8)), 60)
	for _, skip := range []int{0, 1, 2, 3, 4} {
		t.Run(fmt.Sprintf("after %d reads", skip), func(t *testing.T) {
			fsys := newOpFS()
			res, _, err := writeOn(fsys, items, testOptions())
			if err != nil {
				t.Fatal(err)
			}
			fsys.fail, fsys.skip = "read", skip
			d := disk.New(fsys, nil)
			f, err := d.Open(tmpPath)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := f.Close(); err != nil {
					t.Error(err)
				}
			}()
			r, err := Open(d, f, res.Name, res.TailChecksum, NoCache{})
			if err == nil {
				err = checkWalk(r, items, base.Range{Upper: base.NoUpper()}, nil)
			}
			if !isCorrupted(err) || !errors.Is(err, errDisk) || d.Err() == nil {
				t.Fatalf("the read = %v, and the disk.FS has %v, want corrupted data for both", err, d.Err())
			}
		})
	}
}

func TestAReadOfABrokenFSReturnsTheFirstError(t *testing.T) {
	items := randomItems(rand.New(rand.NewPCG(8, 8)), 60)
	w := write(t, items, testOptions())
	data := slices.Clone(w.bytes)
	blocks := dataBlocks(t, mustOpen(t, w))
	data[blocks[0].Offset] ^= 1
	r, d, err := openBytes(t, data, w, NoCache{})
	if err != nil {
		t.Fatal(err)
	}
	first := errors.New("an earlier failure")
	if err := d.Fail(first); !errors.Is(err, first) {
		t.Fatalf("Fail = %v, want the earlier failure", err)
	}
	_, _, err = r.Get(items[0].Key)
	if !errors.Is(err, first) {
		t.Fatalf("the get of a changed block after an earlier failure = %v, want the earlier failure", err)
	}
}
