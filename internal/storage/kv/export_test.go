package kv

import (
	"bytes"
	"errors"
	"sync"
	"time"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// RangeDeletionsLast returns a copy of b in which each delete of a range
// comes after the other writes of b. A store with a deliberate defect of the
// tests writes it in place of b, so that a delete of a range removes the
// sets that come after it in the same batch.
func RangeDeletionsLast(b *Batch) *Batch {
	out := &Batch{buf: b.buf, large: b.large, applied: b.applied}
	for _, last := range []bool{false, true} {
		for _, o := range b.ops {
			if (o.kind == opDeleteRange) == last {
				out.ops = append(out.ops, o)
			}
		}
	}
	return out
}

// NewPoolWith allocates a Pool with the fixed values f for tests.
func NewPoolWith(f base.Fixed) *Pool { return newPool(f) }

// OpenWith opens a Store as Open does, with the fixed values f in place of
// the fixed values of the memory budget when f is not nil. With stepped, the
// owner goroutine runs steps only when Step of a SteppedStore asks for them.
func OpenWith(fsys vfs.FS, dir string, o Options, f *base.Fixed, stepped bool) (*EngineStore, error) {
	o.fixed, o.stepped = f, stepped
	return Open(fsys, dir, o)
}

// Fixed returns the fixed values of the Store.
func (s *EngineStore) Fixed() base.Fixed { return s.fixed }

// Broken reports whether the storage engine of the Store broke.
func (s *EngineStore) Broken() bool { return s.isBroken() }

// OwnerEnded reports whether the owner goroutine of the Store returned.
func (s *EngineStore) OwnerEnded() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// TestClock is a clock that a test moves. It moves only when the test moves
// it. It is safe for concurrent use.
type TestClock struct {
	mu sync.Mutex
	t  time.Time
}

// NewTestClock returns a TestClock at t.
func NewTestClock(t time.Time) *TestClock { return &TestClock{t: t} }

// Now returns the time of the clock.
func (c *TestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Advance moves the clock forward by d.
func (c *TestClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// SteppedStore is a Store on the storage engine whose owner goroutine runs
// steps only when Step asks for them, so that the runner of the model test
// knows each point at which batches become durable. Its Flush runs the steps
// until each batch that has an applied record is durable, and then flushes.
type SteppedStore struct {
	*EngineStore
	Clock *TestClock
}

// Step runs the steps of the storage engine in the owner goroutine until
// there is none, or until a step made more batches durable. When there was
// no step, it freezes the active memtable.
func (s SteppedStore) Step() error { return s.step() }

// Advance moves the clock of the Store forward by d.
func (s SteppedStore) Advance(d time.Duration) { s.Clock.Advance(d) }

// Flush runs the steps until the durable applied record is the applied
// record of the Store, and then flushes. Each batch of the tests that use it
// has an applied record.
func (s SteppedStore) Flush() error {
	for range 64 {
		applied, err := s.Applied()
		if err != nil {
			return err
		}
		durable, err := s.DurableApplied()
		if err != nil {
			return err
		}
		if bytes.Equal(applied, durable) {
			return s.EngineStore.Flush()
		}
		if err := s.Step(); err != nil {
			return err
		}
	}
	return errors.New("the steps of a SteppedStore made no progress")
}
