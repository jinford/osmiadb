package halt

import (
	"context"
	"errors"

	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// Log is a Log Layer that passes each call to another Log Layer, and calls a
// stop function when that Log Layer could not make a write durable, or could
// not read committed data correctly. Run also calls it when it ends for
// another reason than the end of its context or Close: then the State
// Machine refused a committed entry, or the Log Layer has a defect.
//
// With Stop of a Halter as the stop function, the call that stops the
// process does not return while the process ends. So no caller sees the
// error, and no caller can try the operation again.
type Log struct {
	log  loglayer.Log
	stop func(ctx context.Context, err error) error
}

var _ loglayer.Log = (*Log)(nil)

// NewLog returns a Log Layer that passes each call to l, and calls stop with
// each failure that stops the process. The call returns the error of stop.
func NewLog(l loglayer.Log, stop func(ctx context.Context, err error) error) *Log {
	return &Log{log: l, stop: stop}
}

// stopOnFatal calls the stop function when err is fatal, and returns err
// otherwise.
func (l *Log) stopOnFatal(ctx context.Context, err error) error {
	if err != nil && Fatal(err) {
		return l.stop(ctx, err)
	}
	return err
}

func (l *Log) Append(ctx context.Context, data []byte) (statemachine.LSN, error) {
	lsn, err := l.log.Append(ctx, data)
	if err != nil {
		return 0, l.stopOnFatal(ctx, err)
	}
	return lsn, nil
}

func (l *Log) WaitCommitted(ctx context.Context, lsn statemachine.LSN) error {
	return l.stopOnFatal(ctx, l.log.WaitCommitted(ctx, lsn))
}

func (l *Log) CommittedLSN() statemachine.LSN { return l.log.CommittedLSN() }

func (l *Log) Run(ctx context.Context, sm loglayer.StateMachine) error {
	err := l.log.Run(ctx, sm)
	switch {
	case err == nil, errors.Is(err, loglayer.ErrClosed):
		return err
	case ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return err
	}
	return l.stop(ctx, err)
}

func (l *Log) Checkpointed(lsn statemachine.LSN) error {
	return l.stopOnFatal(context.Background(), l.log.Checkpointed(lsn))
}

func (l *Log) Close() error {
	return l.stopOnFatal(context.Background(), l.log.Close())
}
