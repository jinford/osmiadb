package txn

import (
	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// Tx is one transaction: a view of the state at its snapshot, and the writes
// of its statements over it. It is the exec.Txn of each statement of the
// transaction. A Tx is not safe for concurrent use.
type Tx struct {
	view     *statemachine.View
	snapshot *Snapshot
	// release removes the snapshot from the registry.
	release       func(*Snapshot)
	writes        buffer
	reads         readSet
	preconditions []exec.Precondition
	// step is the index of the statement that runs, in its batch.
	step int
	// closed is true after close.
	closed bool
}

var _ exec.Txn = (*Tx)(nil)

// newTx returns the transaction that reads view, whose snapshot snap is in
// the registry s.
func newTx(view *statemachine.View, snap *Snapshot, s *Snapshots) *Tx {
	return &Tx{view: view, snapshot: snap, release: s.release, writes: newBuffer()}
}

// Snapshot returns the snapshot that tx reads.
func (t *Tx) Snapshot() *Snapshot { return t.snapshot }

// Reads returns the reads of tx that decide its conflicts, in the order of
// the reads. The caller does not change them.
func (t *Tx) Reads() []Read { return t.reads.reads }

// Writes returns the writes of tx, as the effects of its entry, in the order
// of the keys.
func (t *Tx) Writes() []statemachine.Effect { return t.writes.effects() }

// Get returns the value at key, and records the read of key.
func (t *Tx) Get(key []byte) ([]byte, bool, error) {
	t.reads.key(t.step, key)
	return t.Lookup(key)
}

// Lookup returns the value at key: the last write of tx at key, or the value
// at the snapshot when tx did not delete a range that holds key.
func (t *Tx) Lookup(key []byte) ([]byte, bool, error) {
	if w, ok := t.writes.get(key); ok {
		return w.value, !w.deleted, nil
	}
	if t.writes.dropped(key) {
		return nil, false, nil
	}
	return t.view.Get(key)
}

// Scan calls fn with each key from lower up to upper and its value, as tx
// reads them, and records the read of the range.
func (t *Tx) Scan(lower, upper []byte, fn func(key, value []byte) error) error {
	t.reads.span(t.step, lower, upper)
	// pending holds the keys of the range that tx wrote, which the scan has
	// not passed yet.
	pending := t.writes.keys(lower, upper)
	// written passes to fn each key of pending before limit that tx put, and
	// every key of pending when limit is nil.
	written := func(limit []byte) error {
		for len(pending) > 0 && (limit == nil || pending[0] < string(limit)) {
			k := pending[0]
			pending = pending[1:]
			if w, _ := t.writes.get([]byte(k)); !w.deleted {
				if err := fn([]byte(k), w.value); err != nil {
					return err
				}
			}
		}
		return nil
	}
	err := t.view.Scan(lower, upper, func(key, value []byte) error {
		if err := written(key); err != nil {
			return err
		}
		if len(pending) == 0 || pending[0] != string(key) {
			if t.writes.dropped(key) {
				return nil
			}
			return fn(key, value)
		}
		pending = pending[1:]
		if w, _ := t.writes.get(key); !w.deleted {
			return fn(key, w.value)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return written(nil)
}

// Put writes value at key.
func (t *Tx) Put(key, value []byte) { t.writes.put(key, value) }

// Delete removes key.
func (t *Tx) Delete(key []byte) { t.writes.del(key) }

// Require adds the precondition p of the commit.
func (t *Tx) Require(p exec.Precondition) { t.preconditions = append(t.preconditions, p) }

// close closes the view of tx, and removes its snapshot from the registry.
// A second call does nothing.
func (t *Tx) close() error {
	if t.closed {
		return nil
	}
	t.closed = true
	t.release(t.snapshot)
	return t.view.Close()
}
