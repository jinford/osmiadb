package txn

import (
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/sql/exec"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// Tx is one transaction: a view of the state at its snapshot, and the writes
// of its statements over it. It is the exec.Txn of each statement of the
// transaction. A Tx is not safe for concurrent use.
type Tx struct {
	view     *statemachine.View
	snapshot *Snapshot
	// snapshots is the registry of the snapshot.
	snapshots     *Snapshots
	writes        buffer
	reads         readSet
	preconditions []precondition
	// used holds the IDs of the tables whose definitions the statements of
	// tx used.
	used map[catalog.ObjectID]struct{}
	// ids gives the object IDs of the new objects of tx.
	ids *objectIDs
	// gaveIDs is true when tx took an object ID.
	gaveIDs bool
	// step is the index of the statement that runs, in its batch.
	step int
	// err is the first failure of the record of the reads or of the
	// writes, such as TX_TOO_LARGE, or SNAPSHOT_EXPIRED. After it, each read
	// returns it, so the statement that runs stops.
	err error
	// closed is true after close.
	closed bool
}

var _ exec.Txn = (*Tx)(nil)

// newTx returns the transaction of l that reads view, whose snapshot snap
// is in the registry of l.
func (l *Leader) newTx(view *statemachine.View, snap *Snapshot) *Tx {
	return &Tx{view: view, snapshot: snap, snapshots: l.snapshots, writes: newBuffer(), ids: &l.ids}
}

// Snapshot returns the snapshot that tx reads.
func (t *Tx) Snapshot() *Snapshot { return t.snapshot }

// Reads returns the reads of tx that decide its conflicts, in the order of
// the reads. The caller does not change them.
func (t *Tx) Reads() []Read { return t.reads.reads }

// Writes returns the writes of tx, as the mutations of its entry, in the order
// of the keys.
func (t *Tx) Writes() []logentry.Mutation { return t.writes.mutations(t.writes.keys(nil, nil)) }

// failed returns the first failure of the record of the reads or of the
// writes of tx, or nil. When tx did not fail before, failed checks that tx
// has not held its snapshot past the limit, and fails tx with
// SNAPSHOT_EXPIRED when it has.
func (t *Tx) failed() error {
	if t.err == nil {
		t.err = t.snapshots.check(t.snapshot, holderTransaction)
	}
	return t.err
}

// fail keeps err as the failure of tx, unless tx failed before, and returns
// the failure of tx.
func (t *Tx) fail(err error) error {
	if t.err == nil {
		t.err = err
	}
	return t.err
}

// checkWrites makes tx fail with TX_TOO_LARGE when its writes are over
// their limit. A later read returns the failure.
func (t *Tx) checkWrites() {
	if t.err == nil {
		t.err = t.writes.tooLarge()
	}
}

// Get returns the value at key, and records the read of key.
func (t *Tx) Get(key []byte) ([]byte, bool, error) {
	if t.err != nil {
		return nil, false, t.err
	}
	if err := t.reads.key(t.step, key); err != nil {
		return nil, false, t.fail(err)
	}
	return t.Lookup(key)
}

// Lookup returns the value at key: the last write of tx at key, or the value
// at the snapshot when tx did not delete a range that holds key.
func (t *Tx) Lookup(key []byte) ([]byte, bool, error) {
	if t.err != nil {
		return nil, false, t.err
	}
	if w, ok := t.writes.get(key); ok {
		return w.value, !w.deleted, nil
	}
	if t.writes.dropped(key) {
		return nil, false, nil
	}
	return t.view.Get(key)
}

// scanCheckKeys is the number of the keys after which a scan checks again
// that its transaction has not held its snapshot past the limit.
const scanCheckKeys = 1024

// Scan calls fn with each key from lower up to upper and its value, as tx
// reads them, and records the read of the range. It stops when tx fails,
// such as when fn writes over the limit of the writes, or when tx held its
// snapshot past the limit.
func (t *Tx) Scan(lower, upper []byte, fn func(key, value []byte) error) error {
	if err := t.failed(); err != nil {
		return err
	}
	if err := t.reads.span(t.step, lower, upper); err != nil {
		return t.fail(err)
	}
	call := fn
	keys := 0
	fn = func(key, value []byte) error {
		if err := call(key, value); err != nil {
			return err
		}
		if keys++; keys%scanCheckKeys == 0 {
			return t.failed()
		}
		return t.err
	}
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

// Put writes value at key. When the writes of tx grow over their limit, tx
// fails with TX_TOO_LARGE.
func (t *Tx) Put(key, value []byte) {
	t.writes.put(key, value)
	t.checkWrites()
}

// Delete removes key. When the writes of tx grow over their limit, tx fails
// with TX_TOO_LARGE.
func (t *Tx) Delete(key []byte) {
	t.writes.del(key)
	t.checkWrites()
}

// precondition is a precondition of the commit, and the statement that
// added it.
type precondition struct {
	exec.Precondition
	step int
}

// Require adds the precondition p of the commit.
func (t *Tx) Require(p exec.Precondition) {
	t.preconditions = append(t.preconditions, precondition{Precondition: p, step: t.step})
}

// UseTable records that a statement of tx used the definition of the table
// id. The commit of tx conflicts when an entry after the snapshot of tx
// dropped the table, and tx wrote.
func (t *Tx) UseTable(id catalog.ObjectID) {
	if t.used == nil {
		t.used = map[catalog.ObjectID]struct{}{}
	}
	t.used[id] = struct{}{}
}

// close closes the view of tx, and removes its snapshot from the registry.
// A second call does nothing.
func (t *Tx) close() error {
	if t.closed {
		return nil
	}
	t.closed = true
	t.snapshots.release(t.snapshot)
	return t.view.Close()
}
