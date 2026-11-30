package server

import (
	"context"

	"github.com/osmiadb/osmia/internal/engine/txn"
	"github.com/osmiadb/osmia/internal/metrics"
)

// startLeader waits until the State Machine of store applied every entry
// that the Log Layer committed, and starts the leader on it. The leader
// records the metrics of the transactions in reg. The server
// stays in the phase starting during the wait, while the Log Layer replays
// the WAL.
//
// startLeader fails with the error of ctx when ctx ends first, and with the
// error of the stop when the storage stops the process first.
func startLeader(ctx context.Context, d Deps, store *storage, reg *metrics.Registry) (*txn.Leader, error) {
	views := store.machine.Views()
	select {
	case <-views.Wait(store.log.CommittedLSN()):
	case err := <-store.failed:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return txn.Start(ctx, txn.Config{Log: store.log, Views: views, Clock: d.Clock, Metrics: reg})
}
