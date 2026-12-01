package txn

import (
	"fmt"
	"math"
	"sync"

	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// objectIDs gives the object IDs of the new objects of the transactions.
// A transaction takes an ID from it, and not from the id_counter key of its
// snapshot, so the ID is not a read of the transaction, and two transactions
// that create objects at the same time do not conflict. It never gives an ID
// twice, also to two transactions that run at the same time. An ID of a
// transaction that does not commit is not given again either.
//
// Its methods are safe for concurrent use.
type objectIDs struct {
	mu sync.Mutex
	// highest is the highest object ID that the leader gave, or that the
	// id_counter key held when the leader started.
	highest catalog.ObjectID
}

// next returns an object ID that the instance never gave.
func (o *objectIDs) next() (catalog.ObjectID, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.highest == math.MaxUint64 {
		return 0, fmt.Errorf("the instance gave every object ID up to %d", o.highest)
	}
	o.highest++
	return o.highest, nil
}

// counter returns the write of the highest object ID that the leader gave
// to the id_counter key. That ID is at least the ID of each object that a
// transaction committed, and only grows. The caller holds the token of
// serial, so the values that the entries write do not go back in the order
// of their LSNs.
func (o *objectIDs) counter() (statemachine.Effect, error) {
	o.mu.Lock()
	highest := o.highest
	o.mu.Unlock()
	value, err := catalog.EncodeIDCounter(highest)
	if err != nil {
		return nil, err
	}
	return statemachine.TablePut{Key: catalog.IDCounterKey(), Value: value}, nil
}

// NewObjectID returns an object ID that the instance never gave. It is not a
// read of tx. The commit of tx writes the counter of the IDs.
func (t *Tx) NewObjectID() (catalog.ObjectID, error) {
	id, err := t.ids.next()
	if err != nil {
		return 0, err
	}
	t.gaveIDs = true
	return id, nil
}

// withCounter returns effects, the effects of the entry of tx, with the
// write of the counter of the object IDs when tx took an ID. The caller
// holds the token of serial.
func (l *Leader) withCounter(tx *Tx, effects []statemachine.Effect) ([]statemachine.Effect, error) {
	if !tx.gaveIDs {
		return effects, nil
	}
	c, err := l.ids.counter()
	if err != nil {
		return nil, err
	}
	return append(effects, c), nil
}
