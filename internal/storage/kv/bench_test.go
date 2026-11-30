package kv_test

import (
	"fmt"
	"testing"

	"github.com/jinford/osmiadb/internal/storage/kv"
	"github.com/jinford/osmiadb/internal/vfs"
)

// BenchmarkWrite measures one Write of the batch of a small entry: one put of
// a value of 100 bytes, and an applied record. The store keeps its data in
// memory, so the benchmark measures the path of a Write, and not a disk. The
// batches are built before the timer starts, and the loop has only the call
// of Write. Each Write replaces the value of one of 4,096 keys.
func BenchmarkWrite(b *testing.B) {
	const keys = 4096
	s, err := kv.Open(vfs.NewMem(), "kv", kv.Options{})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	b.Cleanup(func() {
		if err := s.Close(); err != nil {
			b.Errorf("Close: %v", err)
		}
	})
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
}
