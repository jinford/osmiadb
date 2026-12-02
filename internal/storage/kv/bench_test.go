package kv_test

import (
	"fmt"
	"testing"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/types/keyenc"
	"github.com/osmiadb/osmia/internal/vfs"
)

// benchStores are the stores that the benchmarks measure, each with the
// function that opens it in the directory "kv" on fsys.
var benchStores = []struct {
	name string
	open func(fsys vfs.FS) (kv.Store, error)
}{
	{"pebble", func(fsys vfs.FS) (kv.Store, error) { return kv.Open(fsys, "kv", kv.Options{}) }},
	{"engine", func(fsys vfs.FS) (kv.Store, error) {
		s, err := kv.OpenEngine(fsys, "kv", kv.EngineOptions{Clock: clock.Real{}, Group: keyenc.Group})
		if err != nil {
			return nil, err
		}
		return s, nil
	}},
}

// openBench opens the store on fsys, and closes it at the end of the
// benchmark.
func openBench(b *testing.B, open func(vfs.FS) (kv.Store, error), fsys vfs.FS) kv.Store {
	b.Helper()
	s, err := open(fsys)
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	b.Cleanup(func() {
		if err := s.Close(); err != nil {
			b.Errorf("Close: %v", err)
		}
	})
	return s
}

// BenchmarkWrite measures one Write of the batch of a small entry: one put of
// a value of 100 bytes, and an applied record. The store keeps its data in
// memory, so the benchmark measures the path of a Write, and not a disk. The
// batches are built before the timer starts, and the loop has only the call
// of Write. Each Write replaces the value of one of 4,096 keys.
func BenchmarkWrite(b *testing.B) {
	for _, st := range benchStores {
		b.Run("store="+st.name, func(b *testing.B) {
			const keys = 4096
			s := openBench(b, st.open, vfs.NewMem())
			value := make([]byte, 100)
			batches := make([]*kv.Batch, keys)
			for i := range batches {
				batches[i] = new(kv.Batch)
				batches[i].Set(fmt.Appendf(nil, "key %06d", i), value)
				batches[i].SetApplied([]byte{0x08, 0x80, 0x80, 0x04})
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.Write(batches[i%keys]); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// benchKey returns the key number i of the read benchmarks.
func benchKey(i int) []byte { return fmt.Appendf(nil, "key %07d", i) }

// readPlaces are the places of the keys of the read benchmarks: the
// memtable; the files after a Close and a cold open of the store; and the
// memtable with 1,024 range deletions that delete no key, between the keys,
// which a View taken after them reads.
var readPlaces = []struct {
	name string
	keys int
	// files closes the store after the writes, and opens it again.
	files bool
	// deletions is the number of the range deletions.
	deletions int
}{
	{"memtable", 4096, false, 0},
	{"files", 100000, true, 0},
	{"range_deletions", 4096, false, 1024},
}

// readSetup writes the keys of the place to a new store, and returns the
// reader of the benchmark: the store, or a View after the range deletions.
func readSetup(b *testing.B, open func(vfs.FS) (kv.Store, error), keys int, files bool, deletions int) kv.Reader {
	b.Helper()
	fsys := vfs.NewMem()
	s, err := open(fsys)
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	value := make([]byte, 100)
	for first := 0; first < keys; first += 100 {
		var batch kv.Batch
		for i := first; i < min(first+100, keys); i++ {
			batch.Set(benchKey(i), value)
		}
		if err := s.Write(&batch); err != nil {
			b.Fatal(err)
		}
	}
	if files {
		if err := s.Close(); err != nil {
			b.Fatal(err)
		}
		s, err = open(fsys)
		if err != nil {
			b.Fatalf("Open again: %v", err)
		}
	}
	b.Cleanup(func() {
		if err := s.Close(); err != nil {
			b.Errorf("Close: %v", err)
		}
	})
	if deletions == 0 {
		return s
	}
	var batch kv.Batch
	for d := range deletions {
		k := benchKey(d * keys / deletions)
		batch.DeleteRange(append(k, 0), append(k, 1))
	}
	if err := s.Write(&batch); err != nil {
		b.Fatal(err)
	}
	v, err := s.View()
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := v.Close(); err != nil {
			b.Errorf("Close of the View: %v", err)
		}
	})
	return v
}

// BenchmarkGet measures one Get of a key of the store, in turn over the
// keys, in each place of readPlaces.
func BenchmarkGet(b *testing.B) {
	for _, st := range benchStores {
		for _, p := range readPlaces {
			b.Run("store="+st.name+"/place="+p.name, func(b *testing.B) {
				r := readSetup(b, st.open, p.keys, p.files, p.deletions)
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if _, found, err := r.Get(benchKey(i * 7919 % p.keys)); err != nil || !found {
						b.Fatalf("Get: %t, %v", found, err)
					}
				}
			})
		}
	}
}

// BenchmarkScan measures one short walk of 10 keys of the store, from a key
// in turn over the keys, in each place of readPlaces.
func BenchmarkScan(b *testing.B) {
	for _, st := range benchStores {
		for _, p := range readPlaces {
			b.Run("store="+st.name+"/place="+p.name, func(b *testing.B) {
				r := readSetup(b, st.open, p.keys, p.files, p.deletions)
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					first := i * 7919 % (p.keys - 10)
					n := 0
					if err := r.Scan(benchKey(first), benchKey(first+10), func(_, _ []byte) error {
						n++
						return nil
					}); err != nil || n != 10 {
						b.Fatalf("Scan gave %d keys, %v", n, err)
					}
				}
			})
		}
	}
}
