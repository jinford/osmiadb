package memtable

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/block"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/cache"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/datafile"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
)

// The tests of a moved memtable write a frozen memtable into a data file,
// and compare every read of the moved memtable with the same read of the
// memtable, at every number.

// movedKeys are the keys of the batches of the tests of a moved memtable.
// Many hold the byte 0x00, which the key of an item escapes, or 0xff, so
// that the order of the escaped keys meets the order of the keys.
var movedKeys = []string{"", "\x00", "\x00\x00", "\x00\xff", "a", "a\x00", "a\x00\x00", "a\x00b", "a\x01", "a\xff", "ab", "\xff", "\xff\x00"}

// movedProbes are the keys that the reads of a moved memtable ask for: the
// keys of the batches, and keys between them and after them.
var movedProbes = append(slices.Clone(movedKeys), "\x00\x01", "a\x00a", "a\x00\xff", "aa", "b", "\xff\xff")

// movedFixed are the fixed values of the data files of the tests: small
// blocks, so that a file has several blocks and an index of two levels.
func movedFixed() base.Fixed {
	f := modelFixed()
	f.DataBlockSizeTarget = 64
	f.SyncInterval = 1 << 20
	return f
}

// movedBatch returns the operations of a random batch with the number seq,
// on the keys of the moved tests.
func movedBatch(src source, seq uint64) []Op {
	pick := func() []byte { return []byte(movedKeys[src.IntN(len(movedKeys))]) }
	ops := make([]Op, src.IntN(6))
	for i := range ops {
		switch c := src.IntN(20); {
		case c < 10:
			value := []byte{}
			if src.IntN(5) != 0 {
				value = fmt.Appendf(nil, "%d.%d%s", seq, i, bytes.Repeat([]byte("x"), src.IntN(2*modelThreshold)))
			}
			ops[i] = Set(pick(), value)
		case c < 15:
			ops[i] = Delete(pick())
		default:
			r := base.Range{Lower: pick(), Upper: base.NoUpper()}
			if src.IntN(4) != 0 {
				r.Upper = base.UpperAt(pick())
			}
			ops[i] = DeleteRange(r)
		}
	}
	return ops
}

// randomMemtable returns a frozen memtable of random batches from src. It
// returns the number of its last batch.
func randomMemtable(src source, batches int) (*Memtable, uint64, error) {
	m := New(modelFixed())
	var seq uint64
	for range batches {
		seq += 1 + uint64(src.IntN(2))
		if err := m.Insert(seq, movedBatch(src, seq)); err != nil {
			return nil, 0, err
		}
	}
	m.Freeze()
	return m, seq, nil
}

// breaker keeps the first error that a moved memtable breaks the engine
// with, as disk.FS.Fail does.
type breaker struct {
	mu    sync.Mutex
	first error
	calls int
}

func (b *breaker) fail(err error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	if b.first == nil {
		b.first = err
	}
	return b.first
}

// writeFile writes the moved form of m, through w, into a data file on a new
// disk, and returns the bytes of the file.
func writeFile(t testing.TB, m *Memtable, write func(*Memtable, ItemWriter) error) []byte {
	t.Helper()
	mem := vfs.NewMem()
	d := disk.New(mem, nil)
	w, err := datafile.Create(d, "moved", datafile.Options{
		Version:    datafile.FormatVersion1,
		Fixed:      movedFixed(),
		Group:      func([]byte) int { return 0 },
		NoFilter:   true,
		Generation: m.Last(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := write(m, w); err != nil {
		t.Fatal(errors.Join(err, w.Abort()))
	}
	if _, err := w.Finish(); err != nil {
		t.Fatal(err)
	}
	f, err := mem.Open("moved")
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, info.Size())
	if _, err := f.ReadAt(b, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return b
}

// bytesFile is a datafile.File of bytes in memory.
type bytesFile []byte

func (f bytesFile) ReadAt(p []byte, off int64) error {
	if off < 0 || off+int64(len(p)) > int64(len(f)) {
		return diskerr.Corrupted(fmt.Errorf("read %d bytes at %d of %d", len(p), off, len(f)))
	}
	copy(p, f[off:])
	return nil
}

func (f bytesFile) Size() int64 { return int64(len(f)) }

// openFile opens the moved memtable in the bytes of a data file. b breaks
// the engine of the moved memtable.
func openFile(raw []byte, b *breaker) (*Moved, error) {
	return openFileWith(raw, block.Checksum(raw[len(raw)-datafile.TailSize:]), b)
}

// openFileWith opens the moved memtable in the bytes of a data file whose
// tail has the checksum sum, as the engine keeps it in memory.
func openFileWith(raw []byte, sum uint32, b *breaker) (*Moved, error) {
	d := disk.New(vfs.NewMem(), nil)
	name := base.FileNameOf(base.DataFile, raw)
	rd, err := datafile.Open(d, bytesFile(raw), 0, name, sum, cache.New(1<<12))
	if err != nil {
		return nil, err
	}
	return OpenMoved(func(r base.Range) base.Iterator { return rd.Iter(r) }, b.fail)
}

// sameReads returns the first read at n that gives another result from the
// moved memtable mv than from the memtable m: a get of each probe key, and
// walks with seeks over every key and over a random range.
func sameReads(m *Memtable, mv *Moved, n uint64, src source) error {
	for _, k := range movedProbes {
		want, wantL := m.Get([]byte(k), n)
		got, gotL, err := mv.Get([]byte(k), n)
		if err != nil {
			return fmt.Errorf("a get of %q at %d: %w", k, n, err)
		}
		if gotL != wantL || !sameItem(got, want) {
			return fmt.Errorf("a get of %q at %d gave %v, %s from the moved memtable, and %v, %s from the memtable", k, n, got, gotL, want, wantL)
		}
	}
	bounds := base.Range{Lower: []byte(movedProbes[src.IntN(len(movedProbes))]), Upper: base.NoUpper()}
	if src.IntN(4) != 0 {
		bounds.Upper = base.UpperAt([]byte(movedProbes[src.IntN(len(movedProbes))]))
	}
	for _, r := range []base.Range{{Upper: base.NoUpper()}, bounds} {
		want, err := walkAll(m.Walk(n, r))
		if err != nil {
			return err
		}
		got, err := walkAll(mv.Walk(n, r))
		if err != nil {
			return fmt.Errorf("a walk at %d over %s: %w", n, rangeString(r), err)
		}
		if err := sameItems(got, want); err != nil {
			return fmt.Errorf("a walk at %d over %s: %w", n, rangeString(r), err)
		}
		probe := []byte(movedProbes[src.IntN(len(movedProbes))])
		want, err = seekAll(m.Walk(n, r), probe)
		if err != nil {
			return err
		}
		got, err = seekAll(mv.Walk(n, r), probe)
		if err != nil {
			return fmt.Errorf("a seek to %q at %d over %s: %w", probe, n, rangeString(r), err)
		}
		if err := sameItems(got, want); err != nil {
			return fmt.Errorf("a seek to %q at %d over %s: %w", probe, n, rangeString(r), err)
		}
		want, err = walkAllReverse(m.Walk(n, r))
		if err != nil {
			return err
		}
		got, err = walkAllReverse(mv.Walk(n, r))
		if err != nil {
			return fmt.Errorf("a reverse walk at %d over %s: %w", n, rangeString(r), err)
		}
		if err := sameItems(got, want); err != nil {
			return fmt.Errorf("a reverse walk at %d over %s: %w", n, rangeString(r), err)
		}
		want, err = seekLTAll(m.Walk(n, r), probe)
		if err != nil {
			return err
		}
		got, err = seekLTAll(mv.Walk(n, r), probe)
		if err != nil {
			return fmt.Errorf("a SeekLT to %q at %d over %s: %w", probe, n, rangeString(r), err)
		}
		if err := sameItems(got, want); err != nil {
			return fmt.Errorf("a SeekLT to %q at %d over %s: %w", probe, n, rangeString(r), err)
		}
	}
	return nil
}

// walkAll returns copies of the items of it from First, and closes it.
func walkAll(it base.Iterator) ([]base.Item, error) {
	return collect(it, it.First())
}

// seekAll returns copies of the items of it from SeekGE(key), and closes it.
// It moves to the first item before the seek, so that the seek starts from
// another place.
func seekAll(it base.Iterator, key []byte) ([]base.Item, error) {
	it.First()
	return collect(it, it.SeekGE(key))
}

func collect(it base.Iterator, ok bool) ([]base.Item, error) {
	var items []base.Item
	for ; ok; ok = it.Next() {
		item := it.Item()
		items = append(items, base.Item{Key: slices.Clone(item.Key), Kind: item.Kind, Value: slices.Clone(item.Value)})
	}
	if it.Next() {
		return nil, fmt.Errorf("the iterator moved past its end to %q", it.Item().Key)
	}
	if err := it.Close(); err != nil {
		return nil, err
	}
	return items, nil
}

// walkAllReverse returns copies of the items of it from Last, and closes it.
func walkAllReverse(it base.Iterator) ([]base.Item, error) {
	return collectReverse(it, it.Last())
}

// seekLTAll returns copies of the items of it from SeekLT(key), and closes it.
func seekLTAll(it base.Iterator, key []byte) ([]base.Item, error) {
	it.Last()
	return collectReverse(it, it.SeekLT(key))
}

func collectReverse(it base.Iterator, ok bool) ([]base.Item, error) {
	var items []base.Item
	for ; ok; ok = it.Prev() {
		item := it.Item()
		items = append(items, base.Item{Key: slices.Clone(item.Key), Kind: item.Kind, Value: slices.Clone(item.Value)})
	}
	if it.Prev() || it.Next() {
		return nil, fmt.Errorf("the iterator moved past its start to %q", it.Item().Key)
	}
	if err := it.Close(); err != nil {
		return nil, err
	}
	return items, nil
}

// sameItems returns an error unless got and want hold the same items.
func sameItems(got, want []base.Item) error {
	for i := range min(len(got), len(want)) {
		if !sameItem(got[i], want[i]) {
			return fmt.Errorf("the item %d is %q %s %q, want %q %s %q", i, got[i].Key, got[i].Kind, got[i].Value, want[i].Key, want[i].Kind, want[i].Value)
		}
	}
	if len(got) != len(want) {
		return fmt.Errorf("the moved memtable gave %d items, and the memtable %d", len(got), len(want))
	}
	return nil
}

// checkMoved moves a random memtable from src through write, and compares
// the reads at every number from 0 to the number after the last batch.
func checkMoved(t testing.TB, src source, batches int, write func(*Memtable, ItemWriter) error) error {
	m, last, err := randomMemtable(src, batches)
	if err != nil {
		return err
	}
	mv, err := openFile(writeFile(t, m, write), &breaker{})
	if err != nil {
		return err
	}
	for n := range last + 2 {
		if err := sameReads(m, mv, n, src); err != nil {
			return err
		}
	}
	return nil
}

// movedSeeds are the seeds of the tests of a moved memtable.
var movedSeeds = []uint64{1, 2, 3, 4, 5, 6, 7, 8}

// TestAMovedMemtableReadsAsTheMemtableAtEveryNumber writes random memtables
// with keys that hold the bytes 0x00 and 0xff, large values, delete marks,
// and range deletions into data files, and compares each get, walk, and seek
// of the moved memtable with the memtable, at every number.
func TestAMovedMemtableReadsAsTheMemtableAtEveryNumber(t *testing.T) {
	for _, seed := range movedSeeds {
		if err := checkMoved(t, rand.New(rand.NewPCG(seed, 431)), 30, (*Memtable).WriteMoved); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
	}
}

// dropOne is a defect of WriteMoved: it drops the write i of the writes of
// values that are not empty. Each such value names its batch and its
// operation, so no other write has it. It fails when the memtable has no
// such write i.
func dropOne(i int) func(*Memtable, ItemWriter) error {
	return func(m *Memtable, w ItemWriter) error {
		seen := 0
		err := m.WriteMoved(writerFunc(func(it base.Item) error {
			if it.Key[0] == movedWrite && it.Kind == base.KindValue && len(it.Value) > 0 {
				seen++
				if seen == i+1 {
					return nil
				}
			}
			return w.Add(it)
		}))
		if err == nil && seen <= i {
			err = fmt.Errorf("the memtable has %d writes of values, and the defect drops the write %d", seen, i)
		}
		return err
	}
}

type writerFunc func(base.Item) error

func (f writerFunc) Add(it base.Item) error { return f(it) }

// TestTheComparisonFindsAMovedMemtableThatLostAWrite drops one write of a
// value from the file. The write is the state of its key at its own number,
// and no other write has its value, so a read at that number finds the loss.
func TestTheComparisonFindsAMovedMemtableThatLostAWrite(t *testing.T) {
	for _, seed := range movedSeeds {
		if err := checkMoved(t, rand.New(rand.NewPCG(seed, 431)), 30, dropOne(int(seed%4))); err == nil {
			t.Errorf("seed %d: the comparison passed a moved memtable that lost a write", seed)
		}
	}
}

func FuzzMovedReadsAsTheMemtable(f *testing.F) {
	f.Add([]byte("\x05\x02\x00\x03\x01\x13\x04\x02\x00\x10\x01\x00\x07\x12\x05\x03\x00\x02\x09"))
	f.Add([]byte("\x00\x04\x14\x03\x01\x02\x00\x00\x08\x01\x05\x0b\x00\x0c\x02\x13\x06\x01\x02\x03"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if err := checkMoved(t, &bytesSource{b: data}, min(len(data)/4, 30), (*Memtable).WriteMoved); err != nil {
			t.Fatal(err)
		}
	})
}

// TestAMemtableWithNoItemMovesToAFileWithItsHeaderOnly moves a memtable whose
// batches have no write and no range deletion that is not empty. Its file
// holds the header, and each read finds nothing, as the memtable does.
func TestAMemtableWithNoItemMovesToAFileWithItsHeaderOnly(t *testing.T) {
	m := New(movedFixed())
	if err := m.Insert(1, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.Insert(2, []Op{DeleteRange(rng("b", "a"))}); err != nil {
		t.Fatal(err)
	}
	m.Freeze()
	items := 0
	if err := m.WriteMoved(writerFunc(func(base.Item) error { items++; return nil })); err != nil || items != 1 {
		t.Fatalf("WriteMoved gave %d items, %v, want the header only", items, err)
	}
	mv, err := openFile(writeFile(t, m, (*Memtable).WriteMoved), &breaker{})
	if err != nil {
		t.Fatal(err)
	}
	src := rand.New(rand.NewPCG(1, 431))
	for n := range uint64(4) {
		if err := sameReads(m, mv, n, src); err != nil {
			t.Fatal(err)
		}
	}
}
