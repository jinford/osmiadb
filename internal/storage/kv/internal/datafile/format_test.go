package datafile

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/block"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/fuzzcheck"
)

// unhex returns the bytes of the hexadecimal parts, which may have spaces.
func unhex(t testing.TB, parts ...string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(strings.Join(parts, ""), " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// storedItems are the items of storedFile.
var storedItems = []base.Item{
	{Key: []byte("apple"), Kind: base.KindValue, Value: []byte("x")},
	{Key: []byte("apricot"), Kind: base.KindDelete},
	{Key: []byte("avocado"), Kind: base.KindValueRef, Ref: base.ValueRef{File: 1, Ordinal: 2, Size: 3, Checksum: 4}},
	{Key: []byte("banana"), Kind: base.KindValue, Value: []byte{}},
}

// storedOptions are the options of the writer of storedFile.
func storedOptions() Options {
	f := testFixed()
	f.DataBlockSizeTarget = 110
	f.LargeValueThreshold = 1
	f.FilterBitsPerKey = 10
	return Options{Version: FormatVersion1, Fixed: f, Group: firstByte, Generation: 5, Number: 2}
}

// storedFile returns a data file of storedItems, as the format version 1
// stores it.
func storedFile(t testing.TB) []byte {
	return unhex(t,
		// the data block of apple, apricot, and avocado
		"00",
		"03000000 01000000 10000000 19000000 00000000",
		"61", "01 02 03",
		"70706c65 70726963 766f6361",
		"04000000 0a000000 10000000",
		"01000000 01000000 19000000",
		"70706c65 707269636f74 766f6361646f",
		"78",
		"0100000000000000 02000000 0300000000000000 04000000",
		// the data block of banana
		"00",
		"01000000 06000000 00000000 00000000 00000000",
		"62616e616e61", "01", "00000000", "00000000", "00000000",
		// the root index block, a leaf: the separator b of the first data
		// block, which is after avocado and before banana, and the
		// separator banana of the last data block, which share the prefix b
		"00",
		"02000000 01000000 05000000 00000000",
		"62",
		"00000000 616e616e",
		"00000000 05000000",
		"0000000000000000 6600000000000000",
		"66000000 28000000",
		"c4e94858 fa2c9038",
		"616e616e61",
		// the filter: 6 probes and 64 bits
		"00",
		"06000000 00000000",
		"080d5c095114095c",
		// the properties
		"00",
		"0400000000000000 0100000000000000 0100000000000000 3b00000000000000 0500000000000000 02000000",
		"05000000 06000000 01000000 00000000",
		"6170706c65", "62616e616e61",
		"01000000 61 0100000000000000",
		// the tail
		"8e00000000000000 47000000 6f121e46",
		"d500000000000000 11000000 21814e3e",
		"e600000000000000 55000000 7ddc6d9a",
		"3b01000000000000 00000000 00000000",
		"01000000 01000000 01000000",
	)
}

func TestTheWriterWritesTheStoredFile(t *testing.T) {
	w := write(t, storedItems, storedOptions())
	want := storedFile(t)
	if !bytes.Equal(w.bytes, want) {
		t.Fatalf("the file of the stored items is\n%x\nwant\n%x", w.bytes, want)
	}
}

func TestReadAStoredFile(t *testing.T) {
	data := storedFile(t)
	tail := data[len(data)-TailSize:]
	w := written{res: Result{Name: base.FileNameOf(base.DataFile, data), TailChecksum: block.Checksum(tail)}}
	r, _, err := openBytes(t, data, w, noCache())
	if err != nil {
		t.Fatal(err)
	}
	want := Properties{
		Version: FormatVersion1, Items: 4, Deletes: 1, ValueRefs: 1, RawBytes: 59, Generation: 5, Number: 2,
		Smallest: []byte("apple"), Largest: []byte("banana"),
		Groups: []GroupBytes{{Prefix: []byte("a"), Bytes: 1}},
	}
	if !sameProperties(r.Properties(), want) || !r.HasFilter() || r.tail.Height != 1 {
		t.Fatalf("the stored file has the properties %+v, a filter %t, and an index of height %d", r.Properties(), r.HasFilter(), r.tail.Height)
	}
	if err := checkWalk(r, storedItems, base.Range{Upper: base.NoUpper()}, nil); err != nil {
		t.Fatal(err)
	}
	for _, k := range probeKeys(storedItems) {
		if err := checkGet(r, storedItems, k); err != nil {
			t.Fatal(err)
		}
	}
}

// storedTail returns a good tail.
func storedTail() Tail {
	return Tail{
		Root:       block.Handle{Offset: 100, Size: 10, Checksum: 1},
		Filter:     block.Handle{Offset: 110, Size: 20, Checksum: 2},
		Properties: block.Handle{Offset: 130, Size: 30, Checksum: 3},
		Extension:  block.Handle{Offset: 160},
		Height:     2, FilterMethod: Bloom, Version: FormatVersion1,
	}
}

func TestDecodeTailRefusesABadTail(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*Tail)
		want   string
	}{
		{"another version", func(t *Tail) { t.Version = 2 }, "format version 2"},
		{"no height", func(t *Tail) { t.Height = 0 }, "height 0"},
		{"too high", func(t *Tail) { t.Height = maxHeight + 1 }, "height 41"},
		{"an empty root", func(t *Tail) { t.Root.Size = 0; t.Root.Offset = 110 }, "neither can be empty"},
		{"empty properties", func(t *Tail) { t.Properties.Size = 0; t.Extension.Offset = 130 }, "neither can be empty"},
		{"a filter with no method", func(t *Tail) { t.FilterMethod = NoFilter }, "no filter has a filter"},
		{"an empty Bloom filter", func(t *Tail) { t.Filter.Size = 0; t.Filter.Offset = 130 }, "filter of 0 bytes"},
		{"another filter method", func(t *Tail) { t.FilterMethod = 2 }, "filter method 2"},
		{"a gap after the root", func(t *Tail) { t.Root.Offset = 99 }, "the root of a data file"},
		{"a gap after the filter", func(t *Tail) { t.Filter.Size = 19 }, "the filter of a data file"},
		{"a gap after the properties", func(t *Tail) { t.Extension.Offset = 161 }, "the properties of a data file"},
		{"a root after the largest offset", func(t *Tail) { t.Root.Offset = 1 << 63 }, "the root of a data file"},
		{"an extension that ends after the largest offset", func(t *Tail) {
			const top = 1<<63 - 1
			t.Root.Offset, t.Filter.Offset, t.Properties.Offset = top-60, top-50, top-30
			t.Extension = block.Handle{Offset: top, Size: 2}
		}, "ends after the largest offset"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tail := storedTail()
			c.change(&tail)
			_, err := DecodeTail(AppendTail(nil, tail))
			if !isCorrupted(err) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("DecodeTail = %v, want corrupted data that says %q", err, c.want)
			}
		})
	}
	if _, err := DecodeTail(make([]byte, TailSize-1)); !isCorrupted(err) {
		t.Fatalf("DecodeTail of a short tail = %v, want corrupted data", err)
	}
	if _, err := DecodeTail(AppendTail(nil, storedTail())); err != nil {
		t.Fatalf("DecodeTail of a good tail = %v", err)
	}
	noFilter := storedTail()
	noFilter.FilterMethod, noFilter.Filter, noFilter.Root.Offset = NoFilter, block.Handle{}, 120
	if _, err := DecodeTail(AppendTail(nil, noFilter)); err != nil {
		t.Fatalf("DecodeTail of a good tail with no filter = %v", err)
	}
}

// storedProps returns the body of good properties.
func storedProps() Properties {
	return Properties{
		Items: 5, Deletes: 2, ValueRefs: 3, RawBytes: 100, Generation: 9, Number: 1,
		Smallest: []byte("a"), Largest: []byte("z"),
		Groups: []GroupBytes{{Prefix: []byte(""), Bytes: 1}, {Prefix: []byte("a"), Bytes: 2}},
	}
}

func TestDecodePropertiesRefusesBadProperties(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*Properties)
		want   string
	}{
		{"no item", func(p *Properties) { p.Items, p.Deletes, p.ValueRefs = 0, 0, 0 }, "no item"},
		{"more delete marks than items", func(p *Properties) { p.Deletes, p.ValueRefs = 6, 0 }, "6 delete marks"},
		{"more marks and references than items", func(p *Properties) { p.ValueRefs = 4 }, "4 value references"},
		{"one item with two keys", func(p *Properties) { p.Items, p.Deletes, p.ValueRefs = 1, 0, 0 }, "one item"},
		{"keys out of order", func(p *Properties) { p.Smallest, p.Largest = p.Largest, p.Smallest }, "not before the largest"},
		{"the same key twice", func(p *Properties) { p.Largest = p.Smallest }, "not before the largest"},
		{"fewer raw bytes than the keys", func(p *Properties) { p.RawBytes = 1 }, "fewer than the 2 bytes"},
		{"a group of no bytes", func(p *Properties) { p.Groups[1].Bytes = 0 }, "0 bytes of large values"},
		{"groups out of order", func(p *Properties) { p.Groups[0], p.Groups[1] = p.Groups[1], p.Groups[0] }, "not after the group before it"},
		{"the same group twice", func(p *Properties) { p.Groups[1].Prefix = nil }, "not after the group before it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := storedProps()
			c.change(&p)
			_, err := DecodeProperties(AppendProperties(nil, p), FormatVersion1)
			if !isCorrupted(err) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("DecodeProperties = %v, want corrupted data that says %q", err, c.want)
			}
		})
	}
	good := AppendProperties(nil, storedProps())
	for _, c := range []struct {
		name string
		body []byte
	}{
		{"a short header", good[:propsHeaderSize-1]},
		{"a short key", good[:propsHeaderSize+1]},
		{"a short group", good[:len(good)-1]},
		{"a byte after the end", append(slices.Clone(good), 0)},
		{"too many groups", func() []byte {
			b := slices.Clone(good)
			binary.LittleEndian.PutUint32(b[52:], 1<<30)
			return b
		}()},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := DecodeProperties(c.body, FormatVersion1); !isCorrupted(err) {
				t.Fatalf("DecodeProperties = %v, want corrupted data", err)
			}
		})
	}
	if _, err := DecodeProperties(good, FormatVersion1); err != nil {
		t.Fatalf("DecodeProperties of good properties = %v", err)
	}
}

func TestDecodeBloomRefusesABadFilter(t *testing.T) {
	good := buildBloom([]uint64{1, 2, 3}, 10)
	for _, c := range []struct {
		name string
		body []byte
		want string
	}{
		{"no probe", append([]byte{0, 0, 0, 0}, good[4:]...), "0 probes"},
		{"too many probes", append([]byte{31, 0, 0, 0}, good[4:]...), "31 probes"},
		{"no bits", good[:filterHeader], "no bits"},
		{"a short header", good[:filterHeader-1], ""},
		{"a long extension", append(slices.Clone(good[:4]), 0xff, 0, 0, 0), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := decodeBloom(c.body); !isCorrupted(err) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("decodeBloom = %v, want corrupted data that says %q", err, c.want)
			}
		})
	}
	f, err := decodeBloom(good)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []uint64{1, 2, 3} {
		if !f.mayContain(h) {
			t.Fatalf("the filter does not hold the hash %d that it was built with", h)
		}
	}
}

// filterHeader is the size of the fixed part of the body of a Bloom filter.
const filterHeader = 8

func TestTheBloomFilterOfABuildHasTheSizeAndTheProbesOfItsBitsPerKey(t *testing.T) {
	for _, c := range []struct {
		keys       int
		bitsPerKey int64
		probes     uint32
		bytes      int
	}{
		{1, 10, 6, 8},
		{100, 10, 6, 125},
		{100, 1, 1, 13},
		{10, 100, 30, 125},
	} {
		f, err := decodeBloom(buildBloom(make([]uint64, c.keys), c.bitsPerKey))
		if err != nil {
			t.Fatal(err)
		}
		if f.probes != c.probes || len(f.bits) != c.bytes {
			t.Errorf("the filter of %d keys with %d bits for each has %d probes and %d bytes, want %d and %d", c.keys, c.bitsPerKey, f.probes, len(f.bits), c.probes, c.bytes)
		}
	}
}

func FuzzDecodeTail(f *testing.F) {
	f.Add(AppendTail(nil, storedTail()))
	data := storedFile(f)
	f.Add(data[len(data)-TailSize:])
	f.Fuzz(func(t *testing.T, b []byte) {
		tail, err := DecodeTail(b)
		fuzzcheck.Alloc(t, len(b), func() { _, _ = DecodeTail(b) })
		if err != nil {
			if !isCorrupted(err) {
				t.Fatalf("DecodeTail = %v, want corrupted data", err)
			}
			return
		}
		fuzzcheck.SameBytes(t, "tail", b, AppendTail(nil, tail))
	})
}

func FuzzDecodeProperties(f *testing.F) {
	f.Add(AppendProperties(nil, storedProps()))
	f.Add(AppendProperties(nil, props(1, "", "")))
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := DecodeProperties(b, FormatVersion1)
		fuzzcheck.Alloc(t, len(b), func() { _, _ = DecodeProperties(b, FormatVersion1) })
		if err != nil {
			if !isCorrupted(err) {
				t.Fatalf("DecodeProperties = %v, want corrupted data", err)
			}
			return
		}
		fuzzcheck.SameBytes(t, "properties", b, AppendProperties(nil, p))
	})
}

func FuzzDecodeBloom(f *testing.F) {
	f.Add(buildBloom([]uint64{1, 2, 3}, 10))
	f.Add(append([]byte{1, 0, 0, 0, 2, 0, 0, 0, 9, 9}, 0xff))
	f.Fuzz(func(t *testing.T, b []byte) {
		bl, err := decodeBloom(b)
		fuzzcheck.Alloc(t, len(b), func() { _, _ = decodeBloom(b) })
		if err != nil {
			if !isCorrupted(err) {
				t.Fatalf("decodeBloom = %v, want corrupted data", err)
			}
			return
		}
		fuzzcheck.SameBytes(t, "Bloom filter", b, appendBloom(nil, bl))
	})
}
