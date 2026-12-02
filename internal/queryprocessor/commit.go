package queryprocessor

import (
	"context"
	"errors"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/queryprocessor/txn"
)

// errConflict is the failure of the commit of a transaction that conflicts:
// a transaction that committed after its snapshot wrote a key in a range
// that it read. Its writes are not in an entry.
var errConflict = errors.New("a transaction that committed after the snapshot of the transaction wrote into a range that the transaction read")

// errHistoryLimit is the failure of the commit of a transaction whose
// snapshot is before an entry that the history of the Adjudicator dropped at
// its budget. It is a conflict, so errors.Is reports errConflict for it too.
var errHistoryLimit = errors.Join(errConflict, errors.New("the history of the committed writes dropped an entry after the snapshot at its budget"))

// conflictError is the failure of the commit of a transaction that the
// Adjudicator aborted. It is errConflict.
type conflictError struct {
	// last is the LSN to read from: the LSN of the last entry that the
	// Adjudicator had appended when it found the conflict. The state at last
	// has the writes of each entry that the transaction conflicted with.
	last logentry.LSN
	// reason is the reason of the abort.
	reason commitrequest.Reason
}

func (e conflictError) Error() string { return e.Unwrap().Error() }

// Unwrap returns errHistoryLimit for an abort at the budget of the history,
// and errConflict for the other aborts.
func (e conflictError) Unwrap() error {
	if e.reason == commitrequest.HistoryLimit {
		return errHistoryLimit
	}
	return errConflict
}

// send sends a commit request to the Adjudicator: at the same time as the
// other runs, or in a run alone.
type send func(context.Context, commitrequest.Request) (commitrequest.Answer, error)

// commit commits tx, and returns when the State Machine applied its entry. It
// sends the commit request of tx with send. A transaction that wrote nothing
// sends no request, and never conflicts.
//
// The request holds the reads of tx and of the checks of its preconditions
// on its snapshot. commit fails with conflictError when an entry after the
// snapshot wrote into one of them, or dropped a table that tx used, and when
// the Adjudicator no longer knows what such an entry wrote. When a
// precondition does not hold, the request has no write, and commit fails
// with the error of the precondition only when the request does not
// conflict. A table that tx used and another transaction dropped makes the
// statement that used it fail in the commit order, also when the statement
// read no key of the table. The batch of tx then runs again.
//
// When the catalog changed after the snapshot, and the request does not
// conflict, the Adjudicator answers BuildAgain. commit then builds the writes
// of tx again from its rows, with the new catalog, and sends the request
// again. It does not read again.
//
// The entry joins the group of the entries that the Journal makes durable
// together, so the commits that arrive together share one sync.
func (p *Processor) commit(ctx context.Context, tx *txn.Tx, send send) error {
	if err := tx.Failed(); err != nil {
		return abort(tx, err)
	}
	if tx.WroteNothing() {
		return tx.Close()
	}
	start := p.wall.Now()
	req, failure, err := tx.Request()
	if err != nil {
		return abort(tx, err)
	}
	if err := tx.Close(); err != nil {
		return err
	}
	for {
		ans, err := send(ctx, req)
		if err != nil {
			return err
		}
		switch ans.Kind {
		case commitrequest.Aborted:
			return conflictError{last: ans.LSN, reason: ans.Reason}
		case commitrequest.BuildAgain:
			if req, err = p.buildAgain(ctx, tx, req, ans.Catalog); err != nil {
				return err
			}
			continue
		case commitrequest.Unknown:
			return ans.Err
		case commitrequest.Committed:
		}
		if failure != nil {
			return failure
		}
		// Each entry keeps more old versions for the live snapshots, so the
		// snapshots that passed their limit end here.
		p.snapshots.expire()
		if err := p.applied(ctx, ans.LSN); err != nil {
			return err
		}
		p.metrics.TxCommitTook(p.wall.Now().Sub(start))
		return nil
	}
}

// buildAgain returns req, the request of tx, with the writes of tx built
// again with the catalog at lsn, which the answer BuildAgain gave. It waits
// until the State Machine applied the entry at lsn, and reads the catalog of
// the last state that it applied: the catalog of lsn, or of a later
// version. The new request has the version of that catalog. The rows that tx
// wrote give their keys and values again through the table access, and tx
// reads no row again.
func (p *Processor) buildAgain(ctx context.Context, tx *txn.Tx, req commitrequest.Request, lsn logentry.LSN) (commitrequest.Request, error) {
	if err := p.waitApplied(ctx, lsn); err != nil {
		return commitrequest.Request{}, err
	}
	view, err := p.storage.View()
	if err != nil {
		return commitrequest.Request{}, stateStopped()
	}
	v := p.catalogs.Take(view.CatalogVersion())
	req, err = tx.BuildAgain(req, view, v)
	p.catalogs.Release(v)
	if cerr := view.Close(); err == nil {
		err = cerr
	}
	return req, err
}

// applied waits until the State Machine applied the entry at lsn, which the
// Journal committed, and then releases the commit of the entry in the
// Adjudicator. When StopWaiting ends the wait first, applied returns nil:
// the entry is committed, and a later start applies it.
func (p *Processor) applied(ctx context.Context, lsn logentry.LSN) error {
	defer p.adj.Release(lsn)
	select {
	case <-p.storage.Wait(lsn):
	case <-p.adj.Stopped():
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// abort closes tx, which failed with err, and returns err.
func abort(tx *txn.Tx, err error) error {
	if cerr := tx.Close(); cerr != nil {
		return errors.Join(err, cerr)
	}
	return err
}
