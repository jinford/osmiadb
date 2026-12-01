package memtable

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math/rand/v2"
	"sort"
	"strings"
	"syscall"
	"testing"

	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/block"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/datafile"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/fuzzcheck"
)

// goldenMemtable returns the memtable of the golden file: writes of keys
// with the byte 0x00, a large value, delete marks, an empty value, and range
// deletions with and without an upper bound.
func goldenMemtable(t testing.TB) *Memtable {
	t.Helper()
	m := New(movedFixed())
	for _, b := range []struct {
		seq uint64
		ops []Op
	}{
		{1, []Op{Set(key("a"), key("1")), Set(key("a\x00"), key("two")), Set(key("b"), key("large value")), Delete(key("c"))}},
		{2, []Op{DeleteRange(rng("a\x00", "b")), Set(key("a"), key("3"))}},
		{4, []Op{Set(key("a\x00"), key("")), Delete(key("a")), DeleteRange(from("c\xff"))}},
	} {
		if err := m.Insert(b.seq, b.ops); err != nil {
			t.Fatal(err)
		}
	}
	m.Freeze()
	return m
}

// goldenMoved is the data file of the moved form of goldenMemtable, of the
// format version 1 of a data file, with the blocks of movedFixed.
var goldenMoved = strings.Join([]string{
	"000100000001000000000000000800000000000000000100000000000000000800000002000000000000000001000000",
	"090000000000000014000000000000000000000000000000000100000000000000001400000002000000000000000200",
	"000000000000610001620002000000010000000800000000000000000000000000000000000000000800000000000000",
	"000000002b000000000000002b0000003f00000070980e9d3cd89e360000000000000000000100000009000000000000",
	"001300000000000000000000000000000001010000000000000000130000000400000000000000020000000000000063",
	"ff0000010000000c00000000000000000000000000000001610001fffffffffffffffb02000000000000000000000000",
	"000200000000000000150000000000000000000000016100010900000015000000b400000000000000f2000000000000",
	"003e0000002e000000613caafaa9a659c900000000000000000101610001fffffffffffffffb00020000000000000015",
	"00000000000000000000000161000109000000150000006a0000000000000020010000000000004a00000056000000bf",
	"c1dbb0211fa41e00000000000000000001610001fffffffffffffffb00010000000c0000000000000001000000000000",
	"0001610001fffffffffffffffd010000000000000000010000003300010000000c000000000000000100000000000000",
	"01610001fffffffffffffffe010000000000000000010000003100020000000b000000020000000000000001610001ff",
	"fffffffffffffd000000fe0000000100000002000000cc01000000000000fb010000000000002f0000002f00000098bd",
	"d8456cca700cfdfe00010000000e000000000000000000000000000000016100ff0001fffffffffffffffb0100000000",
	"000000000000000000010000000e000000000000000300000000000000016100ff0001fffffffffffffffe0100000000",
	"000000000300000074776f00020000000d0000000200000000000000016100ff0001fffffffffffffffb000000fe0000",
	"0001000000020000007802000000000000a80200000000000030000000330000002fea1c779078203afbfe0002000000",
	"03000000140000000000000001610001ffffffff0001ff09000000140000002a02000000000000db020000000000004e",
	"000000500000002f4732658e328dd401fffffffffffffffeff0001fffffffffffffffe00020000000300000014000000",
	"0000000001610001ffffffff0001ff090000001400000076010000000000002b0300000000000056000000580000001d",
	"388f1bbc634eff01fffffffffffffffbff0001fffffffffffffffe00010000000c000000000000000b00000000000000",
	"01620001fffffffffffffffe0100000000000000000b0000006c617267652076616c756500010000000c000000000000",
	"00000000000000000001630001fffffffffffffffe020000000000000000000000000002000000010000001600000000",
	"00000001620001ff630001ff0b00000016000000db030000000000001404000000000000390000002e0000005333d4e2",
	"eb23dcb9620001fffffffffffffffe630001fffffffffffffffe00010000000c000000000000000000000001630001ff",
	"fffffffffffffe00000000000000004204000000000000580000000f99a80400010000000c0000000000000000000000",
	"01630001fffffffffffffffe00000000000000009a0400000000000035000000a3d86d4f000200000001000000180000",
	"0000000000016100ff00630001ff0d000000180000008303000000000000cf0400000000000058000000350000004745",
	"ac93d383d4ef6100ff0001fffffffffffffffe630001fffffffffffffffe00010000000c000000000000000000000001",
	"630001fffffffffffffffe000000000000000004050000000000005a00000086c8560a000a0000000000000002000000",
	"000000000000000000000000040000000000000000000000010000000c00000001000000000000000001630001ffffff",
	"fffffffffe000000003a000000000000005e050000000000003500000069d0edb2000000000000000000000000000000",
	"0093050000000000004e000000df55d477e1050000000000000000000000000000050000000000000001000000",
}, "")

func goldenBytes(t *testing.T) []byte {
	t.Helper()
	b, err := hex.DecodeString(goldenMoved)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestTheMovedFormOfAMemtableHasTheGoldenBytes writes the golden memtable,
// and compares the bytes with the golden file. A change of the bytes is a
// change of the format.
func TestTheMovedFormOfAMemtableHasTheGoldenBytes(t *testing.T) {
	got := writeFile(t, goldenMemtable(t), (*Memtable).WriteMoved)
	if want := goldenBytes(t); !bytes.Equal(got, want) {
		t.Fatalf("the moved form has the bytes\n%s\nwant\n%s", hex.EncodeToString(got), goldenMoved)
	}
}

// TestAStoredMovedMemtableOfFormatVersion1Reads reads the golden file, and
// compares its reads with the golden memtable at every number, and with the
// results that the batches give.
func TestAStoredMovedMemtableOfFormatVersion1Reads(t *testing.T) {
	m := goldenMemtable(t)
	mv, err := openFile(goldenBytes(t), &breaker{})
	if err != nil {
		t.Fatal(err)
	}
	src := rand.New(rand.NewPCG(1, 431))
	for n := range uint64(6) {
		if err := sameReads(m, mv, n, src); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		key  string
		n    uint64
		l    Lookup
		kind base.Kind
		v    string
	}{
		{"a", 1, Written, base.KindValue, "1"},
		{"a", 3, Written, base.KindValue, "3"},
		{"a", 4, Written, base.KindDelete, ""},
		{"a\x00", 1, Written, base.KindValue, "two"},
		{"a\x00", 2, RangeDeleted, 0, ""},
		{"a\x00", 4, Written, base.KindValue, ""},
		{"b", 9, Written, base.KindValue, "large value"},
		{"c", 1, Written, base.KindDelete, ""},
		{"c\xff\x00", 3, LookBelow, 0, ""},
		{"c\xff\x00", 4, RangeDeleted, 0, ""},
	} {
		it, l, err := mv.Get(key(c.key), c.n)
		if err != nil || l != c.l || l == Written && (string(it.Key) != c.key || it.Kind != c.kind || string(it.Value) != c.v) {
			t.Errorf("Get(%q, %d) = %q %s %q, %s, %v, want %s %q, %s", c.key, c.n, it.Key, it.Kind, it.Value, l, err, c.kind, c.v, c.l)
		}
	}
}

// listIter is a base.Iterator over items in the order of their keys, in a
// range. When fail is not nil, each move fails with it.
type listIter struct {
	items []base.Item
	rng   base.Range
	i     int
	fail  error
	err   error
}

func (l *listIter) First() bool { return l.SeekGE(l.rng.Lower) }

func (l *listIter) SeekGE(k []byte) bool {
	if bytes.Compare(k, l.rng.Lower) < 0 {
		k = l.rng.Lower
	}
	l.i = sort.Search(len(l.items), func(i int) bool { return bytes.Compare(l.items[i].Key, k) >= 0 })
	return l.valid()
}

func (l *listIter) Next() bool {
	l.i++
	return l.valid()
}

func (l *listIter) valid() bool {
	if l.fail != nil {
		l.err = l.fail
		return false
	}
	return l.i < len(l.items) && l.rng.Upper.After(l.items[l.i].Key)
}

func (l *listIter) Item() base.Item { return l.items[l.i] }
func (l *listIter) Err() error      { return l.err }
func (l *listIter) Close() error    { return l.err }

// listOf returns the ItemReader of items, which must be in the order of
// their keys. Its iterators fail with fail when it is not nil.
func listOf(fail error, items ...base.Item) ItemReader {
	return func(r base.Range) base.Iterator { return &listIter{items: items, rng: r, fail: fail} }
}

// The items of the crafted moved memtables of the tests.
func header(dels uint64) base.Item {
	return base.Item{Key: headerKey, Kind: base.KindValue, Value: appendHeader(nil, dels)}
}

func deletion(i, seq uint64, r base.Range) base.Item {
	return base.Item{Key: appendDeletionKey(nil, i), Kind: base.KindValue, Value: appendDeletionValue(nil, seq, r)}
}

func writeItem(k string, seq uint64, kind base.Kind, v string) base.Item {
	return base.Item{Key: appendWriteKey(nil, key(k), seq), Kind: kind, Value: key(v)}
}

// rawWrite is the item of a write whose key is the bytes b.
func rawWrite(b string) base.Item {
	return base.Item{Key: key(b), Kind: base.KindValue, Value: key("v")}
}

// TestAMovedMemtableWithBadItemsBreaksTheEngineAndGivesNoResult reads moved
// memtables whose items are not what WriteMoved writes, or whose iterators
// fail. Each read returns the error with which the moved memtable broke the
// engine, and no item (SE-6).
func TestAMovedMemtableWithBadItemsBreaksTheEngineAndGivesNoResult(t *testing.T) {
	eio := diskerr.Corrupted(syscall.EIO)
	for _, c := range []struct {
		name  string
		fail  error
		items []base.Item
		want  error
	}{
		{"no header", nil, nil, diskerr.ErrDataCorrupted},
		{"a header of 7 bytes", nil, []base.Item{{Key: headerKey, Kind: base.KindValue, Value: make([]byte, 7)}}, diskerr.ErrDataCorrupted},
		{"a failed read of the header", eio, []base.Item{header(0)}, syscall.EIO},
		{"a write of a value reference", nil, []base.Item{header(0), writeItem("k", 1, base.KindValueRef, "")}, diskerr.ErrDataCorrupted},
		{"a key of a write with a byte after its number", nil, []base.Item{header(0), rawWrite("\x01k\x00\x01" + strings.Repeat("\xff", 9))}, diskerr.ErrDataCorrupted},
		{"fewer range deletions than the header says", nil, []base.Item{header(2), deletion(0, 1, from("a")), writeItem("k", 2, base.KindValue, "v")}, diskerr.ErrDataCorrupted},
		{"an empty range deletion", nil, []base.Item{header(1), deletion(0, 1, rng("b", "a")), writeItem("k", 2, base.KindValue, "v")}, diskerr.ErrDataCorrupted},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := &breaker{}
			check := func(what string, err error) {
				t.Helper()
				if !errors.Is(err, c.want) || b.first == nil || !errors.Is(err, b.first) {
					t.Fatalf("%s = %v, want the first error %v that has %v", what, err, b.first, c.want)
				}
			}
			mv, err := OpenMoved(listOf(nil, c.items...), b.fail)
			if c.fail != nil {
				_, err = OpenMoved(listOf(c.fail, c.items...), b.fail)
			}
			if err != nil {
				check("OpenMoved", err)
				return
			}
			it, l, err := mv.Get(key("k"), 9)
			if it.Key != nil || l != LookBelow {
				t.Fatalf("a failed get gave %v, %s", it, l)
			}
			check("Get", err)
			w := mv.Walk(9, base.Range{Upper: base.NoUpper()})
			if w.First() || w.SeekGE(key("k")) || w.Next() {
				t.Fatalf("a failed walk is at %v", w.Item())
			}
			check("Err of a walk", w.Err())
			check("Close of a walk", w.Close())
		})
	}
}

// TestAFailedIteratorOfAMovedMemtableBreaksTheEngine opens a moved memtable
// whose later iterators fail, and reads it.
func TestAFailedIteratorOfAMovedMemtableBreaksTheEngine(t *testing.T) {
	eio := diskerr.Corrupted(syscall.EIO)
	items := []base.Item{header(1), deletion(0, 1, from("x")), writeItem("k", 2, base.KindValue, "v")}
	opened := false
	read := func(r base.Range) base.Iterator {
		if !opened {
			opened = true
			return &listIter{items: items, rng: r}
		}
		return &listIter{items: items, rng: r, fail: eio}
	}
	b := &breaker{}
	mv, err := OpenMoved(read, b.fail)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := mv.Get(key("k"), 9); !errors.Is(err, syscall.EIO) {
		t.Fatalf("Get = %v, want the failure of the read", err)
	}
	w := mv.Walk(9, base.Range{Upper: base.NoUpper()})
	if w.First() || !errors.Is(w.Err(), syscall.EIO) || !errors.Is(w.Close(), syscall.EIO) {
		t.Fatalf("a walk = %v, want the failure of the read", w.Err())
	}
	if b.calls == 0 {
		t.Fatal("the moved memtable did not break the engine")
	}
}

// TestAWalkThatMeetsABadKeyAfterAWriteStops walks a moved memtable whose
// second write of a key has a bad key. The walk gives the first key, and
// then stops with corrupted data when it moves past it.
func TestAWalkThatMeetsABadKeyAfterAWriteStops(t *testing.T) {
	items := []base.Item{header(0), writeItem("k", 2, base.KindValue, "v"), writeItem("k", 1, base.KindValue, "old"), rawWrite("\x01l")}
	slices := func(items []base.Item) []base.Item {
		sort.Slice(items, func(i, j int) bool { return bytes.Compare(items[i].Key, items[j].Key) < 0 })
		return items
	}
	b := &breaker{}
	mv, err := OpenMoved(listOf(nil, slices(items)...), b.fail)
	if err != nil {
		t.Fatal(err)
	}
	w := mv.Walk(9, base.Range{Upper: base.NoUpper()})
	if !w.First() || string(w.Item().Key) != "k" || string(w.Item().Value) != "v" {
		t.Fatalf("the walk is at %v, want k=v", w.Item())
	}
	if w.Next() || !errors.Is(w.Err(), diskerr.ErrDataCorrupted) || b.calls == 0 {
		t.Fatalf("the walk past the bad key = %v, want corrupted data", w.Err())
	}
}

// TestTheDecodersRefuseEachOtherByte checks each refusal of the decoders of
// the items of a moved memtable: each input differs from bytes that the
// encoder writes.
func TestTheDecodersRefuseEachOtherByte(t *testing.T) {
	seq := func(s uint64) string { return string(appendWriteKey(nil, nil, s)[3:]) }
	for _, k := range []string{
		"",
		"\x00k\x00\x01" + seq(1),
		"\x01k",
		"\x01k\x00",
		"\x01k\x00\x02" + seq(1),
		"\x01k\x00\x01" + seq(1)[1:],
		"\x01k\x00\x01" + seq(1) + "\x00",
		"\x01k\x00\x01" + seq(0),
	} {
		if _, _, err := decodeWriteKey(nil, key(k)); !errors.Is(err, diskerr.ErrDataCorrupted) {
			t.Errorf("decodeWriteKey(%q) = %v, want corrupted data", k, err)
		}
	}
	good := deletion(3, 7, rng("a", "b"))
	value := func(seq, n uint64, rest string) []byte {
		v := appendDeletionValue(nil, seq, base.Range{Upper: base.NoUpper()})[:16]
		v[8] = byte(n)
		return append(v, rest...)
	}
	for _, it := range []base.Item{
		{Key: good.Key[:8], Kind: base.KindValue, Value: good.Value},
		{Key: append([]byte{movedWrite}, good.Key[1:]...), Kind: base.KindValue, Value: good.Value},
		{Key: good.Key, Kind: base.KindDelete},
		{Key: good.Key, Kind: base.KindValue, Value: value(7, 0, "")},
		{Key: good.Key, Kind: base.KindValue, Value: value(0, 1, "a\x00")},
		{Key: good.Key, Kind: base.KindValue, Value: value(7, 2, "a\x00")},
		{Key: good.Key, Kind: base.KindValue, Value: value(7, 1, "a\x02")},
		{Key: good.Key, Kind: base.KindValue, Value: value(7, 1, "a\x00b")},
		{Key: good.Key, Kind: base.KindValue, Value: value(7, 1, "b\x01a")},
		{Key: good.Key, Kind: base.KindValue, Value: value(7, 1, "b\x01")},
	} {
		if _, _, _, err := decodeDeletion(it); !errors.Is(err, diskerr.ErrDataCorrupted) {
			t.Errorf("decodeDeletion(%q, %s, %q) = %v, want corrupted data", it.Key, it.Kind, it.Value, err)
		}
	}
	if _, s, r, err := decodeDeletion(good); err != nil || s != 7 || !bytes.Equal(r.Lower, key("a")) {
		t.Errorf("decodeDeletion of a good item = %d, %v, %v", s, r, err)
	}
	for _, it := range []base.Item{
		{Key: key("\x00\x00"), Kind: base.KindValue, Value: appendHeader(nil, 1)},
		{Key: headerKey, Kind: base.KindDelete},
		{Key: headerKey, Kind: base.KindValue, Value: appendHeader(nil, 1)[:7]},
	} {
		if _, err := decodeHeader(it); !errors.Is(err, diskerr.ErrDataCorrupted) {
			t.Errorf("decodeHeader(%q, %s, %q) = %v, want corrupted data", it.Key, it.Kind, it.Value, err)
		}
	}
}

// TestWriteMovedReturnsTheErrorOfTheWriter fails the writer at each item of
// a memtable, and refuses a memtable that is not frozen.
func TestWriteMovedReturnsTheErrorOfTheWriter(t *testing.T) {
	if err := New(movedFixed()).WriteMoved(writerFunc(func(base.Item) error { return nil })); !errors.Is(err, errNotFrozen) {
		t.Fatalf("WriteMoved of a memtable that is not frozen = %v, want %v", err, errNotFrozen)
	}
	m := goldenMemtable(t)
	items := 0
	if err := m.WriteMoved(writerFunc(func(base.Item) error { items++; return nil })); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("the writer fails")
	for i := range items {
		n := 0
		err := m.WriteMoved(writerFunc(func(base.Item) error {
			n++
			if n == i+1 {
				return failure
			}
			return nil
		}))
		if !errors.Is(err, failure) || n != i+1 {
			t.Fatalf("WriteMoved with a failure at the item %d = %v after %d items", i, err, n)
		}
	}
}

func FuzzDecodeMovedItem(f *testing.F) {
	m := goldenMemtable(f)
	if err := m.WriteMoved(writerFunc(func(it base.Item) error {
		f.Add(bytes.Clone(it.Key), uint8(it.Kind), bytes.Clone(it.Value))
		return nil
	})); err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, k []byte, kind uint8, v []byte) {
		it := base.Item{Key: k, Kind: base.Kind(kind), Value: v}
		n := len(k) + len(v)
		switch {
		case bytes.Equal(k, headerKey):
			var dels uint64
			var err error
			fuzzcheck.Alloc(t, n, func() { dels, err = decodeHeader(it) })
			if err == nil {
				fuzzcheck.SameBytes(t, "header", v, appendHeader(nil, dels))
			}
		case len(k) > 0 && k[0] == movedMeta:
			var (
				index, seq uint64
				r          base.Range
				err        error
			)
			fuzzcheck.Alloc(t, n, func() { index, seq, r, err = decodeDeletion(it) })
			if err == nil {
				fuzzcheck.SameBytes(t, "key of a range deletion", k, appendDeletionKey(nil, index))
				fuzzcheck.SameBytes(t, "range deletion", v, appendDeletionValue(nil, seq, r))
			}
		default:
			var (
				dec []byte
				seq uint64
				err error
			)
			fuzzcheck.Alloc(t, n, func() { dec, seq, err = decodeWriteKey(nil, k) })
			if err == nil {
				fuzzcheck.SameBytes(t, "key of a write", k, appendWriteKey(nil, dec, seq))
			}
		}
	})
}

// TestAChangeOfAnyByteOfAMovedFileNeverGivesAWrongResult changes each byte
// of the golden file in turn, and reads it at every number with the checksum
// of the tail of the file before the change, as the engine keeps it. Each
// read gives the result of the memtable or corrupted data, and some read of
// each changed file gives corrupted data (SE-6).
func TestAChangeOfAnyByteOfAMovedFileNeverGivesAWrongResult(t *testing.T) {
	m := goldenMemtable(t)
	raw := goldenBytes(t)
	sum := block.Checksum(raw[len(raw)-datafile.TailSize:])
	failed := 0
	for i := range raw {
		changed := bytes.Clone(raw)
		changed[i] ^= 0x40
		b := &breaker{}
		mv, err := openFileWith(changed, sum, b)
		if err == nil {
			src := rand.New(rand.NewPCG(uint64(i), 431))
			for n := range uint64(6) {
				if err = sameReads(m, mv, n, src); err != nil {
					break
				}
			}
		}
		if err == nil {
			continue
		}
		failed++
		if !errors.Is(err, diskerr.ErrDataCorrupted) {
			t.Fatalf("a change of the byte %d: %v, want corrupted data or the results of the memtable", i, err)
		}
	}
	// A walk over every key reads every block, and a checksum covers each
	// byte, so each change fails a read.
	if failed != len(raw) {
		t.Fatalf("%d of the %d changes failed a read, want each of them", failed, len(raw))
	}
}
