package txn

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/loglayer"
)

// commit commits tx, which ran at the same time as other transactions, and
// returns when the State Machine applied its entry. A transaction that wrote
// nothing has no entry, and never conflicts.
//
// commit checks the preconditions of tx on its snapshot. Then, with the
// token of serial, it checks the reads of tx and of the checks against the
// entries after the snapshot, appends the entry, and adds it to the history.
// It fails with errConflict when one of those entries wrote into a range
// that tx read, or dropped a table that tx used, and with errHistoryLimit
// when the history dropped one of them at its limit. A table that tx used
// and another transaction dropped makes the statement that used it fail in
// the commit order, also when the statement read no key of the table. The
// leader then runs the batch of tx again. The entry joins the group of the
// entries that the Log Layer makes durable together, so the commits that
// arrive together share one sync.
func (l *Leader) commit(ctx context.Context, tx *Tx) error {
	if err := tx.failed(); err != nil {
		return abort(tx, err)
	}
	if tx.writes.empty() {
		return tx.close()
	}
	start := l.wall.Now()
	keys := tx.writes.keys(nil, nil)
	mutations := tx.writes.mutations(keys)
	checks, failure, err := tx.checkPreconditions()
	if err != nil {
		return abort(tx, err)
	}
	reads := newReadIndex(append(checks, tx.reads.reads...))
	if err := l.lock(ctx); err != nil {
		return abort(tx, err)
	}
	if err := l.history.conflicts(tx.snapshot.LSN, reads, tx.used); err != nil {
		last := l.appended
		l.unlock()
		return abort(tx, conflictError{last: last, err: err})
	}
	if failure != nil {
		l.unlock()
		return abort(tx, failure)
	}
	mutations, err = l.withCounter(tx, mutations)
	if err != nil {
		l.unlock()
		return abort(tx, err)
	}
	lsn, err := l.appendTx(ctx, tx, keys, mutations)
	l.unlock()
	if err != nil {
		return err
	}
	return l.committed(ctx, lsn, start)
}

// commitAlone commits tx, which ran alone: the caller holds the token of
// serial since the snapshot of tx, so the state at the snapshot is the last
// committed state. It checks the preconditions of tx on that state, and
// appends the entry of tx. It returns the LSN of the entry, or 0 when tx
// wrote nothing. The caller gives back the token, and then waits for the
// entry with committed.
func (l *Leader) commitAlone(ctx context.Context, tx *Tx) (logentry.LSN, error) {
	if err := tx.failed(); err != nil {
		return 0, abort(tx, err)
	}
	if tx.writes.empty() {
		return 0, tx.close()
	}
	for _, p := range tx.preconditions {
		if err := p.Check(tx.view); err != nil {
			return 0, abort(tx, err)
		}
	}
	keys := tx.writes.keys(nil, nil)
	mutations, err := l.withCounter(tx, tx.writes.mutations(keys))
	if err != nil {
		return 0, abort(tx, err)
	}
	return l.appendTx(ctx, tx, keys, mutations)
}

// appendTx closes tx, appends its entry of mutations, which writes keys, and
// adds the entry to the history. Then it ends the snapshots of the queries
// that passed their limit, drops the entries of the history that no live
// snapshot is before, and drops its oldest entries while it is over its
// limit. The caller holds the token of serial.
func (l *Leader) appendTx(ctx context.Context, tx *Tx, keys []string, mutations []logentry.Mutation) (logentry.LSN, error) {
	if err := tx.close(); err != nil {
		return 0, err
	}
	lsn, err := l.append(ctx, mutations)
	if err != nil {
		return 0, err
	}
	l.history.add(lsn, keys, droppedObjects(mutations))
	// Each entry keeps more old versions for the live snapshots, so the
	// snapshots that passed their limit end here.
	l.snapshots.expire()
	if oldest, ok := l.snapshots.Oldest(); ok {
		l.history.drop(oldest.LSN)
	} else if applied, err := l.views.Applied(); err == nil {
		// A snapshot that a transaction takes later reads the state at
		// applied or after it.
		l.history.drop(applied)
	}
	// When the State Machine stopped, the history keeps the entries that
	// its limit allows. The leader takes no snapshot after that, and the
	// next commit fails.
	l.history.limit()
	l.metrics.TxHistorySize(l.history.size)
	return lsn, nil
}

// committed waits until the State Machine applied the entry at lsn of a
// transaction whose commit began at start, and records the commit in the
// metrics.
func (l *Leader) committed(ctx context.Context, lsn logentry.LSN, start time.Time) error {
	if err := l.await(ctx, lsn); err != nil {
		return err
	}
	l.metrics.TxCommitTook(l.wall.Now().Sub(start))
	return nil
}

// appendEntry appends the entry of mutations, and returns when the State
// Machine applied it.
func (l *Leader) appendEntry(ctx context.Context, mutations []logentry.Mutation) error {
	lsn, err := l.append(ctx, mutations)
	if err != nil {
		return err
	}
	return l.await(ctx, lsn)
}

// append appends the entry of mutations with the leader time of now, and
// returns its LSN. The caller holds the token of serial, so the leader times
// of the entries do not go back in the order of their LSNs.
//
// When append fails, the entry has no LSN, and the Log Layer never commits
// it. It fails with LEADER_UNAVAILABLE when the Log Layer is closed.
func (l *Leader) append(ctx context.Context, mutations []logentry.Mutation) (logentry.LSN, error) {
	data, err := logentry.EncodeEntry(logentry.Entry{LeaderTime: l.clock.Now(), Mutations: mutations})
	if err != nil {
		return 0, fmt.Errorf("encode the entry of %d mutations: %w", len(mutations), err)
	}
	l.waits.handOver(ctx)
	lsn, err := l.log.Append(ctx, data)
	l.waits.handedOver(lsn, err == nil)
	switch {
	case err == nil:
		l.appended = lsn
		return lsn, nil
	case ctx.Err() != nil:
		return 0, ctx.Err()
	case errors.Is(err, loglayer.ErrClosed):
		return 0, dberr.New(reasons.LeaderUnavailable, "the log layer is closed, so the transaction did not commit")
	}
	return 0, fmt.Errorf("append the entry of %d mutations: %w", len(mutations), err)
}

// await waits until the Log Layer committed the entry at lsn, and until the
// State Machine applied it. It fails with COMMIT_RESULT_UNKNOWN when the Log
// Layer cannot tell whether the entry is committed, and when StopWaiting
// ends the wait first.
//
// When the State Machine stops after the commit, await returns nil: the
// entry is committed, and a later start applies it. The same holds when
// StopWaiting ends the wait for the State Machine.
func (l *Leader) await(ctx context.Context, lsn logentry.LSN) error {
	defer l.waits.done(lsn)
	wctx, stop := l.waits.until(ctx)
	defer stop()
	if err := l.log.WaitCommitted(wctx, lsn); err != nil {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case l.waits.passed():
			return dberr.New(reasons.CommitResultUnknown, "the server stopped waiting for the log layer to confirm the commit of the entry of the transaction, because the wait for the transactions in progress reached its limit while the server stops; the transaction may have committed or not")
		}
		return dberr.New(reasons.CommitResultUnknown, "the log layer did not confirm the commit of the entry of the transaction, so the transaction may have committed or not")
	}
	select {
	case <-l.views.Wait(lsn):
		return nil
	case <-wctx.Done():
		return ctx.Err()
	}
}
