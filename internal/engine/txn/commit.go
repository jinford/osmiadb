package txn

import (
	"context"
	"errors"
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// Validator checks each commit against the entries that the leader appended
// after the snapshot of its transaction.
type Validator interface {
	// Validate returns the error of the abort when tx cannot commit. The
	// leader calls it after the preconditions of tx hold, and appends no
	// other entry between the call and the append of the entry of tx.
	Validate(tx *Tx) error
	// Appended tells that the entry of tx got the LSN lsn. The leader calls
	// it before it appends another entry.
	Appended(tx *Tx, lsn statemachine.LSN)
}

// commit commits tx, and returns when the State Machine applied its entry.
// A transaction that wrote nothing has no entry. commit closes the view of
// tx before it appends the entry.
//
// The leader runs tx alone, so the state at its snapshot is the last
// committed state. The preconditions of tx are checked on that state.
func (l *Leader) commit(ctx context.Context, tx *Tx) error {
	if tx.writes.empty() {
		return tx.close()
	}
	for _, p := range tx.preconditions {
		if err := p.Check(tx.view); err != nil {
			return abort(tx, err)
		}
	}
	if l.validator != nil {
		if err := l.validator.Validate(tx); err != nil {
			return abort(tx, err)
		}
	}
	if err := tx.close(); err != nil {
		return err
	}
	lsn, err := l.append(ctx, tx.writes.effects())
	if err != nil {
		return err
	}
	if l.validator != nil {
		l.validator.Appended(tx, lsn)
	}
	return l.await(ctx, lsn)
}

// appendEntry appends the entry of effects, and returns when the State
// Machine applied it.
func (l *Leader) appendEntry(ctx context.Context, effects []statemachine.Effect) error {
	lsn, err := l.append(ctx, effects)
	if err != nil {
		return err
	}
	return l.await(ctx, lsn)
}

// append appends the entry of effects with the leader time of now, and
// returns its LSN. The caller holds the token of serial, so the leader times
// of the entries do not go back in the order of their LSNs.
//
// When append fails, the entry has no LSN, and the Log Layer never commits
// it. It fails with LEADER_UNAVAILABLE when the Log Layer is closed.
func (l *Leader) append(ctx context.Context, effects []statemachine.Effect) (statemachine.LSN, error) {
	data, err := statemachine.EncodeEntry(statemachine.Entry{LeaderTime: l.clock.Now(), Effects: effects})
	if err != nil {
		return 0, fmt.Errorf("encode the entry of %d effects: %w", len(effects), err)
	}
	lsn, err := l.log.Append(ctx, data)
	switch {
	case err == nil:
		l.appended = lsn
		return lsn, nil
	case ctx.Err() != nil:
		return 0, ctx.Err()
	case errors.Is(err, loglayer.ErrClosed):
		return 0, dberr.New(reasons.LeaderUnavailable, "the log layer is closed, so the transaction did not commit")
	}
	return 0, fmt.Errorf("append the entry of %d effects: %w", len(effects), err)
}

// await waits until the Log Layer committed the entry at lsn, and until the
// State Machine applied it. It fails with COMMIT_RESULT_UNKNOWN when the Log
// Layer cannot tell whether the entry is committed.
//
// When the State Machine stops after the commit, await returns nil: the
// entry is committed, and a later start applies it.
func (l *Leader) await(ctx context.Context, lsn statemachine.LSN) error {
	if err := l.log.WaitCommitted(ctx, lsn); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return dberr.New(reasons.CommitResultUnknown, "the log layer did not confirm the commit of the entry of the transaction, so the transaction may have committed or not")
	}
	select {
	case <-l.views.Wait(lsn):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
