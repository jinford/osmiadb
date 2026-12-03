package queryprocessor

import (
	"context"
	"errors"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
)

// leader is what the leader gives the transactions outside their snapshots:
// the object IDs and the numbers of the counters of the AUTO_INCREMENT
// columns, which the Adjudicator gives. The Adjudicator reads a counter that
// it does not hold from the last state that the State Machine applied.
type leader struct{ p *Processor }

func (l leader) NewObjectID() (uint64, error) { return l.p.adj.NewObjectID() }

func (l leader) TakeNumber(ctx context.Context, key []byte, limit uint64) (uint64, error) {
	return l.p.adj.TakeNumber(key, limit, l.read(ctx, key))
}

func (l leader) RaiseCounter(ctx context.Context, key []byte, limit, n uint64) error {
	return l.p.adj.RaiseCounter(key, limit, n, l.read(ctx, key))
}

// read returns the read of the counter at key: it waits until the State
// Machine applied the entry at the LSN from, and reads the counter in the
// last state that the State Machine applied. It fails when ctx ends first,
// and when the State Machine stopped.
func (l leader) read(ctx context.Context, key []byte) commitrequest.ReadCounter {
	return func(from logentry.LSN) (uint64, logentry.LSN, error) {
		if err := l.p.waitApplied(ctx, from); err != nil {
			return 0, 0, err
		}
		view, err := l.p.storage.View()
		if err != nil {
			return 0, 0, stateStopped()
		}
		at := view.LSN()
		value, found, err := view.Get(key)
		err = errors.Join(err, view.Close())
		if err != nil || !found {
			return 0, at, err
		}
		n, err := access.DecodeCounter(value)
		return n, at, err
	}
}
