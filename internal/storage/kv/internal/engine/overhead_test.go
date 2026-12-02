package engine

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/datafile"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
	"github.com/osmiadb/osmia/internal/vfs"
)

// fileBytes writes the items into one new data file, with the fixed values
// f and the groups g, and returns its size.
func fileBytes(t *testing.T, f base.Fixed, g base.GroupFunc, items []base.Item) int64 {
	t.Helper()
	d := disk.New(vfs.NewMem(), nil)
	w, err := datafile.Create(d, "f", datafile.Options{Version: datafile.FormatVersion1, Fixed: f, Group: g, Generation: 1})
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
	return res.Size
}

// TestTheFixedAmountOfAnOutputFileHolds cuts the items of one data file into
// two files at many places, and measures the bytes that the second file
// adds: the sizes of the two files minus the size of the one file. A step
// that cuts its output once more writes these bytes beyond its input. They
// are the parts of a file that do not grow with its items: the tail, the
// properties with the smallest and the largest key, the entry of a group
// that both files hold, the levels of the index above the data blocks, the
// last data block, which a cut leaves short, and the rounding of the filter.
// The parts that grow with the items, the entries of the index and the bits
// of the filter, are in the input too. The items are tiny keys with no
// values, keys of many groups with large values, and keys of 4 KiB, the
// limit of a key. The bytes that a cut adds stay within OutputFileOverhead.
func TestTheFixedAmountOfAnOutputFileHolds(t *testing.T) {
	f := base.LoadFixed(base.NoMemoryLimit)
	f.LargeValueThreshold = 256
	keyGroup := func(key []byte) int { return len(key) }
	pairGroup := func(key []byte) int { return max(len(key)-1, 0) }
	cases := []struct {
		name  string
		group base.GroupFunc
		items func() []base.Item
	}{
		{"tiny keys with no values", firstByte, func() []base.Item {
			var out []base.Item
			for i := range 40000 {
				out = append(out, base.Item{Key: fmt.Appendf(nil, "%05d", i), Kind: base.KindValue})
			}
			return out
		}},
		{"a group for each key, each with a large value", keyGroup, func() []base.Item {
			var out []base.Item
			for i := range 3000 {
				out = append(out, base.Item{Key: fmt.Appendf(nil, "group %06d", i), Kind: base.KindValue, Value: bytes.Repeat([]byte{byte(i)}, 300)})
			}
			return out
		}},
		{"groups of two keys, each with a large value", pairGroup, func() []base.Item {
			var out []base.Item
			for i := range 3000 {
				out = append(out, base.Item{Key: fmt.Appendf(nil, "%s %06d%d", bytes.Repeat([]byte{'g'}, 1000), i/2, i%2), Kind: base.KindValue, Value: bytes.Repeat([]byte{byte(i)}, 300)})
			}
			return out
		}},
		{"keys of 4 KiB", firstByte, func() []base.Item {
			var out []base.Item
			for i := range 4096 {
				key := append(fmt.Appendf(nil, "%05d", i), bytes.Repeat([]byte{'k'}, 4<<10-5)...)
				out = append(out, base.Item{Key: key, Kind: base.KindValue, Value: []byte("v")})
			}
			return out
		}},
	}
	for _, c := range cases {
		items := c.items()
		whole := fileBytes(t, f, c.group, items)
		var most int64
		for _, at := range []int{1, len(items) / 7, len(items) / 3, len(items)/2 + 1, len(items) - 1} {
			added := fileBytes(t, f, c.group, items[:at]) + fileBytes(t, f, c.group, items[at:]) - whole
			most = max(most, added)
		}
		if most > f.OutputFileOverhead {
			t.Errorf("with %s, a cut adds up to %d bytes, more than OutputFileOverhead %d", c.name, most, f.OutputFileOverhead)
		}
		t.Logf("with %s, a file of %d bytes, and a cut adds up to %d bytes", c.name, whole, most)
	}
}
