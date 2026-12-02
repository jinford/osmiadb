// Package applybench_test measures the cost of one Apply of the State
// Machine: the time that the State Machine needs for each committed entry.
//
// The layers keep their data in memory, so the benchmarks measure the path of
// an Apply, and not a disk. They encode the entries before the timer starts,
// and their loop has only the call of Apply.
//
// An Apply runs in the goroutine of its caller. The two benchmarks show when
// that changes: the cost of an Apply that hands work to another goroutine
// depends on what the other CPUs do. When they have no work, each goroutine
// that becomes runnable can make the Go scheduler wake a thread, and one
// wake-up can take longer than the Apply itself. BenchmarkApply measures that
// case with more than one CPU, and BenchmarkApplyBusy measures the case of
// CPUs that all have work. Run both with -cpu=1,4,8. The numbers of the two
// are close to each other while an Apply hands nothing over.
package applybench_test

import (
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/stream"
	"github.com/osmiadb/osmia/internal/testworkers"
	"github.com/osmiadb/osmia/internal/types/keyenc"
	"github.com/osmiadb/osmia/internal/vfs"
)

// keys is the number of entries that a benchmark applies in turn. Each entry
// replaces the values of its own keys.
const keys = 4096

// leaderTime is the leader time of each entry.
var leaderTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// entries returns one encoded entry for each key. An entry has puts table
// changes, each with a value of 100 bytes.
func entries(b *testing.B, puts int) [][]byte {
	b.Helper()
	value := make([]byte, 100)
	encoded := make([][]byte, keys)
	for i := range encoded {
		e := statemachine.Entry{LeaderTime: leaderTime}
		for p := range puts {
			e.Effects = append(e.Effects, statemachine.TablePut{Key: fmt.Appendf(nil, "key %06d %02d", i, p), Value: value})
		}
		data, err := statemachine.EncodeEntry(e)
		if err != nil {
			b.Fatalf("EncodeEntry: %v", err)
		}
		encoded[i] = data
	}
	return encoded
}

// stores are the stores of the Table / State layer that the benchmarks
// measure: the store on Pebble, which Open of the State Machine opens, and
// the store on the storage engine of this module.
var stores = []string{"pebble", "engine"}

// machine returns a Machine with the empty state on a disk in memory, on the
// store of the Table / State layer of the name. It closes the Machine at the
// end of the benchmark.
func machine(b *testing.B, store string) *statemachine.Machine {
	b.Helper()
	var m *statemachine.Machine
	var err error
	if store == "pebble" {
		m, err = statemachine.Open(vfs.NewMem(), "state", statemachine.Options{})
	} else {
		m, err = engineMachine(vfs.NewMem())
	}
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	b.Cleanup(func() {
		if err := m.Close(); err != nil {
			b.Errorf("Close: %v", err)
		}
	})
	return m
}

// engineMachine returns a Machine with the empty state on fsys, whose Table /
// State layer is the store on the storage engine.
func engineMachine(fsys vfs.FS) (*statemachine.Machine, error) {
	tables, err := kv.OpenEngine(fsys, "tables", kv.EngineOptions{Clock: clock.Real{}, Group: keyenc.Group})
	if err != nil {
		return nil, err
	}
	streams, err := stream.Open(fsys, "streams", stream.Options{})
	if err != nil {
		return nil, errors.Join(err, tables.Close())
	}
	m, err := statemachine.New(tables, streams, statemachine.Start{})
	if err != nil {
		return nil, errors.Join(err, streams.Close(), tables.Close())
	}
	return m, nil
}

// apply applies b.N entries to m, and times only that.
func apply(b *testing.B, m *statemachine.Machine, encoded [][]byte) {
	b.Helper()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := m.Apply(statemachine.LSN(i+1), encoded[i%keys]); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
}

// BenchmarkApply measures one Apply while no other goroutine of the process
// has work.
func BenchmarkApply(b *testing.B) {
	for _, store := range stores {
		for _, puts := range []int{1, 10} {
			b.Run(fmt.Sprintf("store=%s/puts=%d", store, puts), func(b *testing.B) {
				apply(b, machine(b, store), entries(b, puts))
			})
		}
	}
}

// BenchmarkApplyBusy measures one Apply while each other CPU runs a goroutine
// that never waits, as on a server whose CPUs all have work.
func BenchmarkApplyBusy(b *testing.B) {
	for _, store := range stores {
		b.Run("store="+store, func(b *testing.B) {
			m := machine(b, store)
			encoded := entries(b, 1)
			var stop atomic.Bool
			busy := testworkers.Start(runtime.GOMAXPROCS(0)-1, func(int) error {
				for !stop.Load() {
				}
				return nil
			})
			apply(b, m, encoded)
			stop.Store(true)
			if err := busy.Wait(); err != nil {
				b.Fatal(err)
			}
		})
	}
}
