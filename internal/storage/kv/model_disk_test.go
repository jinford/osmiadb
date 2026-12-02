//go:build osmiatest

package kv_test

import (
	"errors"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/kv/kvtest"
	"github.com/osmiadb/osmia/internal/testworkers"
	"github.com/osmiadb/osmia/internal/vfs"
)

// stopSeeds are the seeds of the lists that the model test records, each of
// stopOps operations. The model test stops the disk at each boundary of each
// recording, so the lists are short.
var stopSeeds = []uint64{1, 2, 3}

const stopOps = 80

// checkEveryStop records the list of the options on a Store that f opens,
// and checks a stop at each boundary of the recording. It returns the
// number of the boundaries.
func checkEveryStop(f kvtest.Factory, o kvtest.Options) (int, error) {
	r, err := kvtest.Record(f, o)
	if err != nil {
		return 0, err
	}
	return r.Boundaries(), testworkers.Each(r.Boundaries(), r.CheckStop)
}

// TestTheStoreMatchesTheModelAfterAStop records lists of operations on each
// implementation, and stops the disk at each boundary of each recording.
// After each stop, the Store that opens holds the batches up to some batch
// that is not before the last Flush, and no part of a later batch.
func TestTheStoreMatchesTheModelAfterAStop(t *testing.T) {
	for _, im := range impls {
		t.Run(im.name, func(t *testing.T) {
			for _, seed := range stopSeeds {
				n, err := checkEveryStop(im.model, kvtest.Options{Seed: seed, Ops: stopOps, NamesInOrder: im.namesInOrder, Exact: im.exact})
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("the recording of the seed %d has %d boundaries", seed, n)
			}
		})
	}
}

// TestTheModelTestFindsAFlushThatIsNotDurable gives a list of operations to
// a store whose Flush makes nothing durable. Each read without a stop
// matches the model, so only a stop shows the defect: the Store that opens
// after it lacks batches that a Flush returned for.
func TestTheModelTestFindsAFlushThatIsNotDurable(t *testing.T) {
	for _, im := range impls {
		t.Run(im.name, func(t *testing.T) {
			f := withDefect(im.model, func(s kv.Store) kv.Store { return noFlush{s} })
			o := kvtest.Options{Seed: stopSeeds[0], Ops: stopOps, NamesInOrder: im.namesInOrder, Exact: im.exact}
			if err := kvtest.Run(f, vfs.NewMem(), o); err != nil {
				t.Fatalf("without a stop, the model test of the store with the defect failed: %v", err)
			}
			if _, err := checkEveryStop(f, o); !errors.Is(err, kvtest.ErrMismatch) {
				t.Fatalf("the model test of the store with the defect returned %v, want an error with %v", err, kvtest.ErrMismatch)
			}
		})
	}
}

// TestExactFindsABatchThatIsDurableBeforeAFlush gives a list of operations
// to a store that flushes after each Write. The store passes the model test
// without the option Exact, and fails it with Exact, because a stop after a
// Write leaves a batch that no Flush made durable.
func TestExactFindsABatchThatIsDurableBeforeAFlush(t *testing.T) {
	for _, im := range impls {
		t.Run(im.name, func(t *testing.T) {
			f := withDefect(im.model, func(s kv.Store) kv.Store { return flushEachWrite{s} })
			o := kvtest.Options{Seed: stopSeeds[0], Ops: stopOps / 3, NamesInOrder: im.namesInOrder}
			if _, err := checkEveryStop(f, o); err != nil {
				t.Fatalf("without Exact: %v", err)
			}
			o.Exact = true
			if _, err := checkEveryStop(f, o); !errors.Is(err, kvtest.ErrMismatch) {
				t.Fatalf("with Exact, the model test returned %v, want an error with %v", err, kvtest.ErrMismatch)
			}
		})
	}
}

// noFlush is a Store whose Flush returns at once and makes no batch
// durable. So an open after a stop loses the batches that the last Flush
// made durable, unless the Store flushed them on its own.
type noFlush struct{ kv.Store }

func (noFlush) Flush() error { return nil }

// flushEachWrite is a Store that flushes after each Write. It breaks no
// property of the contract, which lets a Store hold the batches after the
// last Flush after a stop. It breaks the property of the option Exact of the
// model test.
type flushEachWrite struct{ kv.Store }

func (s flushEachWrite) Write(b *kv.Batch) error {
	if err := s.Store.Write(b); err != nil {
		return err
	}
	return s.Flush()
}
