// Package journal defines the Journal. The Journal gives each entry an
// LSN, commits the entries, and passes the committed entries to the State
// Machine. The bytes of an entry are opaque to it.
//
// Every Journal keeps the same promises, so that one Journal can replace
// another without a change to the leader or to the State Machine:
//
//   - It gives the entries LSNs in the order in which it receives them.
//   - It never loses an entry that it reported as committed, also across a
//     restart and a change of the leader.
//   - It passes to the State Machine only the committed entries, in LSN
//     order, each one once.
//   - It keeps every committed entry after the last checkpoint that it
//     received: the LSN up to which the state is durable. It keeps no copy
//     of the state, so a State Machine that starts gets the entries after
//     the LSN of its state.
//
// The boundary tests in test/boundary check these promises on every Log
// Layer.
package journal

import (
	"context"
	"errors"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/format/logentry"
)

// Log is a Journal. Its methods are safe for concurrent use.
type Log interface {
	// Append receives the entry with the bytes data. It gives the entry the
	// LSN after the LSN of the entry that it received before, and returns
	// the LSN. The LSNs are 1, 2, 3, and so on. Append does not wait for the
	// commit. WaitCommitted waits for it.
	//
	// When Append returns an error, the entry got no LSN, and the Journal
	// never commits it. Append does not keep data after it returns, so the
	// caller can use data again.
	Append(ctx context.Context, data []byte) (logentry.LSN, error)

	// WaitCommitted waits until the entry that Append gave lsn is committed,
	// and returns nil. A committed entry is never lost. WaitCommitted
	// returns an error when the Journal cannot commit the entry, when it
	// cannot tell whether the entry is committed, or when ctx ends first.
	WaitCommitted(ctx context.Context, lsn logentry.LSN) error

	// CommittedLSN returns the LSN of the last committed entry, or 0 when no
	// entry is committed. The committed entries are the entries at this LSN
	// and before it.
	CommittedLSN() logentry.LSN

	// Run passes the committed entries to sm, in LSN order, each one once.
	// It starts after sm.AppliedLSN(), and passes each entry when it is
	// committed. When the Journal no longer has the entry after
	// sm.AppliedLSN(), because a checkpoint after the state of sm let it
	// drop the entry, Run fails with ErrDataCorrupted in the chain: the state
	// lost what a checkpoint made durable.
	//
	// Run returns when ctx ends, with the error of ctx, when sm fails, with
	// the error of sm, or when the Journal closes, with ErrClosed. When the
	// Journal can commit no more entries because a write failed, Run passes
	// the entries that were committed, and then returns an error with
	// ErrWriteFailed in the chain. Run does not hold a lock of the Journal
	// while it calls sm, so sm can call the methods of the Journal. Only one
	// Run runs at a time.
	Run(ctx context.Context, sm StateMachine) error

	// Checkpointed tells the Journal that the state is durable up to lsn:
	// a checkpoint holds every entry up to lsn. The Journal can drop those
	// entries, and keeps the others. It fails when lsn is after
	// CommittedLSN. A checkpoint that is not after the last one changes
	// nothing.
	Checkpointed(lsn logentry.LSN) error

	// Close stops the Journal. After Close, Run returns ErrClosed, and the
	// other methods that return an error return ErrClosed. Close of a closed
	// Journal returns ErrClosed.
	Close() error
}

// StateMachine is the State Machine as the Journal sees it.
type StateMachine interface {
	// AppliedLSN returns the LSN of the last entry in the state, or 0 for
	// the empty state.
	AppliedLSN() logentry.LSN
	// Apply applies the committed entry at lsn with the bytes data. lsn
	// follows AppliedLSN. Apply must not change data.
	Apply(lsn logentry.LSN, data []byte) error
}

// ErrClosed is the error of a Journal after Close.
var ErrClosed = errors.New("the log layer is closed")

// ErrWriteFailed is in the chain of an error of a Journal that could not
// make a write durable: a sync failed, or a write had an I/O error. The Log
// Layer cannot tell whether the data reached the disk, and a second sync
// does not make it sure, so the Journal does not try the write again. It is
// diskerr.ErrWriteFailed, which also marks the failed writes of the layers
// under the State Machine.
var ErrWriteFailed = diskerr.ErrWriteFailed

// ErrDataCorrupted is in the chain of an error of a Journal that could not
// read committed data correctly: a checksum did not match, or a read had an
// I/O error. The Journal does not skip or repair the data. It is
// diskerr.ErrDataCorrupted, which also marks the corrupted data of the layers
// under the State Machine.
var ErrDataCorrupted = diskerr.ErrDataCorrupted
