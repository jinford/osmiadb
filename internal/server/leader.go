package server

import (
	"context"

	"github.com/osmiadb/osmia/internal/adjudicator"
	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/metrics"
	"github.com/osmiadb/osmia/internal/queryprocessor"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// startLeader waits until the State Machine of store applied every entry
// that the Log Layer committed, and starts the term of the leader on it: a
// new Adjudicator, whose history starts at the last committed entry, and the
// Query Processor on it. Both record their metrics in reg. The server stays
// in the phase starting during the wait, while the Log Layer replays the
// WAL.
//
// startLeader fails with the error of ctx when ctx ends first, and with the
// error of the stop when the storage stops the process first.
func startLeader(ctx context.Context, d Deps, store *storage, reg *metrics.Registry) (*queryprocessor.Processor, error) {
	views := store.machine.Views()
	select {
	case <-views.Wait(store.log.CommittedLSN()):
	case err := <-store.failed:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	state := stateViews{views}
	highest, err := queryprocessor.HighestObjectID(state)
	if err != nil {
		return nil, err
	}
	adj := adjudicator.Start(adjudicator.Config{
		Journal:    store.log,
		Closed:     loglayer.ErrClosed,
		Clock:      d.Clock,
		LeaderTime: views.LeaderTime(),
		Floor:      store.log.CommittedLSN(),
		ObjectIDs:  highest,
		Metrics:    reg,
	})
	return queryprocessor.Start(ctx, queryprocessor.Config{
		Storage:     state,
		Journal:     store.log,
		Adjudicator: adjudicatorOf{adj},
		Clock:       d.Clock,
		Metrics:     reg,
	})
}

// stateViews is the State Machine as the Query Processor asks it for
// snapshots.
type stateViews struct{ *statemachine.Views }

// View returns a view of the last state.
func (s stateViews) View() (queryprocessor.View, error) {
	v, err := s.Views.View()
	if err != nil {
		return nil, err
	}
	return v, nil
}

// adjudicatorOf is the Adjudicator as the Query Processor asks it.
type adjudicatorOf struct{ *adjudicator.Adjudicator }

// Alone begins a run alone.
func (a adjudicatorOf) Alone(ctx context.Context) (queryprocessor.Alone, error) {
	r, err := a.Adjudicator.Alone(ctx)
	if err != nil {
		return nil, err
	}
	return r, nil
}
