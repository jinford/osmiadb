package node

import (
	"context"
	"errors"

	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/journal"
	"github.com/osmiadb/osmia/internal/process/halt"
)

// stoppingLog is a Journal that passes each call to another Journal, and
// calls a stop function when that Journal could not make a write durable, or
// could not read committed data correctly: the failures of halt.Fatal. Run
// also calls it when it ends for another reason than the end of its context
// or Close: then a write of the Journal failed, the State Machine refused a
// committed entry, or the Journal has a defect. So the owner stops after a
// failed write also when no caller waits for the commit of its entry.
//
// With Stop of a halt.Halter as the stop function, the call that stops the
// process does not return while the process ends. So no caller sees the
// error, and no caller can try the operation again.
type stoppingLog struct {
	log  journal.Log
	stop func(ctx context.Context, err error) error
}

// StopOnFailure returns a Journal that passes each call to l, and calls stop
// with each failure after which the owner stops. The call returns the error
// of stop.
func StopOnFailure(l journal.Log, stop func(ctx context.Context, err error) error) journal.Log {
	return &stoppingLog{log: l, stop: stop}
}

// stopOnFatal calls the stop function when err is fatal, and returns err
// otherwise.
func (l *stoppingLog) stopOnFatal(ctx context.Context, err error) error {
	if err != nil && halt.Fatal(err) {
		return l.stop(ctx, err)
	}
	return err
}

func (l *stoppingLog) Append(ctx context.Context, data []byte) (logentry.LSN, error) {
	lsn, err := l.log.Append(ctx, data)
	if err != nil {
		return 0, l.stopOnFatal(ctx, err)
	}
	return lsn, nil
}

func (l *stoppingLog) WaitCommitted(ctx context.Context, lsn logentry.LSN) error {
	return l.stopOnFatal(ctx, l.log.WaitCommitted(ctx, lsn))
}

func (l *stoppingLog) CommittedLSN() logentry.LSN { return l.log.CommittedLSN() }

func (l *stoppingLog) Run(ctx context.Context, sm journal.StateMachine) error {
	err := l.log.Run(ctx, sm)
	switch {
	case err == nil, errors.Is(err, journal.ErrClosed):
		return err
	case ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return err
	}
	return l.stop(ctx, err)
}

func (l *stoppingLog) Checkpointed(lsn logentry.LSN) error {
	return l.stopOnFatal(context.Background(), l.log.Checkpointed(lsn))
}

func (l *stoppingLog) Close() error {
	return l.stopOnFatal(context.Background(), l.log.Close())
}
