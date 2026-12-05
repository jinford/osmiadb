package datafile

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/cache"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
)

// testFixed returns fixed values with small blocks, so that a small file
// has many blocks and an index of several levels.
func testFixed() base.Fixed {
	f := base.LoadFixed(0)
	f.DataBlockSizeTarget = 96
	f.SyncInterval = 256
	f.LargeValueThreshold = 24
	return f
}

// firstByte is a GroupFunc whose group is the first byte of the key.
func firstByte(key []byte) int { return min(len(key), 1) }

// testOptions returns the options of a writer for the tests.
func testOptions() Options {
	return Options{Version: FormatVersion1, Fixed: testFixed(), Group: firstByte, Generation: 7, Number: 3}
}

// tmpPath is the path at which the tests write a file.
const tmpPath = "file.tmp"

// written is a file that a test wrote.
type written struct {
	bytes []byte
	res   Result
}

// write writes items to a new disk in memory, and returns the bytes of the
// file and the Result.
func write(t testing.TB, items []base.Item, opts Options) written {
	t.Helper()
	mem := vfs.NewMem()
	d := disk.New(mem, nil)
	w, err := Create(d, tmpPath, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if err := w.Add(it); err != nil {
			t.Fatal(err)
		}
	}
	res, err := w.Finish()
	if err != nil {
		t.Fatal(err)
	}
	b, err := vfs.ReadFile(mem, tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	return written{bytes: b, res: res}
}

// openBytes puts data on a new disk in memory, and opens it as a data file
// with the name and the checksum of the tail of w. It returns the Reader or
// the error of Open, and the disk.FS.
func openBytes(t testing.TB, data []byte, w written, blocks *cache.Cache) (*Reader, *disk.FS, error) {
	t.Helper()
	return openBytesStore(t, 0, data, w, blocks)
}

func openBytesStore(t testing.TB, store uint32, data []byte, w written, blocks *cache.Cache) (*Reader, *disk.FS, error) {
	t.Helper()
	mem := vfs.NewMem()
	f, err := mem.Create(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	d := disk.New(mem, nil)
	file, err := d.Open(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	r, err := Open(d, file, store, w.res.Name, w.res.TailChecksum, blocks)
	return r, d, err
}

// noCache returns a cache that keeps no block, so that each read of a block
// reaches the disk.
func noCache() *cache.Cache { return cache.New(0) }

// mustOpen opens the file of w.
func mustOpen(t testing.TB, w written) *Reader {
	t.Helper()
	r, _, err := openBytes(t, w.bytes, w, noCache())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// randomItems returns n items with random keys that share prefixes, in the
// order of their keys. Some values are empty, and some are large.
func randomItems(rng *rand.Rand, n int) []base.Item {
	seen := map[string]bool{}
	var items []base.Item
	for len(items) < n {
		key := make([]byte, rng.IntN(7))
		for i := range key {
			key[i] = "ab\x00\xff"[rng.IntN(4)]
		}
		if seen[string(key)] {
			continue
		}
		seen[string(key)] = true
		it := base.Item{Key: key, Kind: base.KindValue}
		switch p := rng.IntN(10); {
		case p < 3:
			it.Value = []byte{}
		case p < 5:
			it.Kind = base.KindDelete
		case p < 6:
			it.Kind = base.KindValueRef
			it.Ref = base.ValueRef{File: base.ValueFileID(rng.Uint64()), Ordinal: rng.Uint32(), Size: rng.Uint64(), Checksum: rng.Uint32()}
		case p < 7:
			it.Value = bytes.Repeat([]byte{byte(rng.IntN(256))}, 24+rng.IntN(200))
		default:
			it.Value = []byte(fmt.Sprintf("v%d", rng.IntN(1000)))
		}
		items = append(items, it)
	}
	slices.SortFunc(items, func(a, b base.Item) int { return bytes.Compare(a.Key, b.Key) })
	return items
}

// sameItem reports whether a and b are the same item.
func sameItem(a, b base.Item) bool {
	return bytes.Equal(a.Key, b.Key) && a.Kind == b.Kind && bytes.Equal(a.Value, b.Value) && a.Ref == b.Ref
}

// reads is the reads that the tests make of a data file: gets and walks.
type reads interface {
	Get(key []byte) (base.Item, bool, error)
	Iter(rng base.Range) *Iter
}

// probeKeys returns the keys of items, and keys that are not in items: before,
// between, and after them.
func probeKeys(items []base.Item) [][]byte {
	keys := [][]byte{{}, {0}, {0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}}
	for _, it := range items {
		keys = append(keys, it.Key, base.KeyAfter(it.Key), append(slices.Clone(it.Key), 'a', 'a'))
		if len(it.Key) > 0 {
			keys = append(keys, it.Key[:len(it.Key)-1])
		}
	}
	return keys
}

// checkGet checks the get of key against the sorted list want. It returns
// an error that says what differs.
func checkGet(r reads, want []base.Item, key []byte) error {
	got, ok, err := r.Get(key)
	if err != nil {
		return err
	}
	i, found := slices.BinarySearchFunc(want, key, func(it base.Item, k []byte) int { return bytes.Compare(it.Key, k) })
	switch {
	case ok != found:
		return fmt.Errorf("the get of %q reports %t, want %t", key, ok, found)
	case found && !sameItem(got, want[i]):
		return fmt.Errorf("the get of %q = %+v, want %+v", key, got, want[i])
	}
	return nil
}

// inRange returns the items of want whose keys are in rng.
func inRange(want []base.Item, rng base.Range) []base.Item {
	var out []base.Item
	for _, it := range want {
		if rng.Contains(it.Key) {
			out = append(out, it)
		}
	}
	return out
}

// checkWalk walks rng from seek, which is nil for First, and checks the
// items against the sorted list want.
func checkWalk(r reads, want []base.Item, rng base.Range, seek []byte) error {
	it := r.Iter(rng)
	var ok bool
	if seek == nil {
		ok = it.First()
	} else {
		ok = it.SeekGE(seek)
	}
	exp := inRange(want, rng)
	if seek != nil {
		exp = slices.DeleteFunc(exp, func(it base.Item) bool { return bytes.Compare(it.Key, seek) < 0 })
	}
	var n int
	for ; ok; ok = it.Next() {
		got := it.Item()
		if n >= len(exp) || !sameItem(got, exp[n]) {
			_ = it.Close()
			return fmt.Errorf("the item %d of the walk of %v from %q is %+v, want the %d items %+v", n, rng, seek, got, len(exp), exp)
		}
		n++
	}
	if err := it.Close(); err != nil {
		return err
	}
	if n != len(exp) {
		return fmt.Errorf("the walk of %v from %q has %d items, want %d", rng, seek, n, len(exp))
	}
	return nil
}

// checkWalkReverse walks rng backward from seek (or Last when !hasSeek), and
// checks the items against the reverse of the sorted list want.
func checkWalkReverse(r reads, want []base.Item, rng base.Range, seek []byte, hasSeek bool) error {
	it := r.Iter(rng)
	var ok bool
	if !hasSeek {
		ok = it.Last()
	} else {
		ok = it.SeekLT(seek)
	}
	exp := inRange(want, rng)
	if hasSeek {
		exp = slices.DeleteFunc(exp, func(it base.Item) bool { return bytes.Compare(it.Key, seek) >= 0 })
	}
	slices.Reverse(exp)
	var n int
	for ; ok; ok = it.Prev() {
		got := it.Item()
		if n >= len(exp) || !sameItem(got, exp[n]) {
			_ = it.Close()
			return fmt.Errorf("the item %d of the reverse walk of %v from %q (%t) is %+v, want the %d items %+v", n, rng, seek, hasSeek, got, len(exp), exp)
		}
		n++
	}
	if err := it.Close(); err != nil {
		return err
	}
	if n != len(exp) {
		return fmt.Errorf("the reverse walk of %v from %q (%t) has %d items, want %d", rng, seek, hasSeek, n, len(exp))
	}
	return nil
}

// readChecks returns each read of the tests for the items want, as a
// function that returns what differs.
func readChecks(want []base.Item, rng *rand.Rand) []func(r reads) error {
	var checks []func(r reads) error
	keys := probeKeys(want)
	for _, k := range keys {
		checks = append(checks, func(r reads) error { return checkGet(r, want, k) })
	}
	checks = append(checks,
		func(r reads) error { return checkWalk(r, want, base.Range{Upper: base.NoUpper()}, nil) },
		func(r reads) error { return checkWalkReverse(r, want, base.Range{Upper: base.NoUpper()}, nil, false) },
	)
	for range 24 {
		lo := keys[rng.IntN(len(keys))]
		up := base.NoUpper()
		if rng.IntN(4) > 0 {
			up = base.UpperAt(keys[rng.IntN(len(keys))])
		}
		var seek []byte
		hasSeek := rng.IntN(2) == 0
		if hasSeek {
			seek = keys[rng.IntN(len(keys))]
		}
		checks = append(checks,
			func(r reads) error { return checkWalk(r, want, base.Range{Lower: lo, Upper: up}, seek) },
			func(r reads) error { return checkWalkReverse(r, want, base.Range{Lower: lo, Upper: up}, seek, hasSeek) },
		)
	}
	return checks
}

// isCorrupted reports whether err has the mark of corrupted data.
func isCorrupted(err error) bool { return errors.Is(err, diskerr.ErrDataCorrupted) }
