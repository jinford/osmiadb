package kv_test

import (
	"errors"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/kv/kvtest"
	"github.com/osmiadb/osmia/internal/vfs"
)

// The lists of the model test come from fixed seeds and have fixed sizes, so
// that the test does the same in each run, and is short. modelSeeds are the
// seeds of the lists without a stop, each of modelOps operations.
var modelSeeds = []uint64{1, 2, 3, 4}

const modelOps = 300

// TestTheStoreMatchesTheModel gives lists of operations to the Store and to
// the model, on a disk in memory, and compares each read. The Store gives
// the runner its steps, so that the runner knows each point at which
// batches become durable.
func TestTheStoreMatchesTheModel(t *testing.T) {
	for _, seed := range modelSeeds {
		if err := kvtest.Run(openStepped(modelFixed()), vfs.NewMem(), kvtest.Options{Seed: seed, Ops: modelOps, Exact: true}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestTheModelTestFindsAWrongRead gives a list of operations to a store with
// a defect that changes what a read returns. The model test reports that
// the store does not match the model.
func TestTheModelTestFindsAWrongRead(t *testing.T) {
	defects := []struct {
		name   string
		defect func(kv.Store) kv.Store
	}{
		{"a view that reads a later write", func(s kv.Store) kv.Store { return liveViews{s} }},
		{"a delete of a range that removes a later set of the same batch", func(s kv.Store) kv.Store { return rangeDeletionsLast{s} }},
	}
	for _, d := range defects {
		t.Run(d.name, func(t *testing.T) {
			err := kvtest.Run(withDefect(openStepped(modelFixed()), d.defect), vfs.NewMem(), kvtest.Options{Seed: modelSeeds[0], Ops: modelOps, Exact: true})
			if !errors.Is(err, kvtest.ErrMismatch) {
				t.Fatalf("the model test of the store with the defect returned %v, want an error with %v", err, kvtest.ErrMismatch)
			}
		})
	}
}
