package halt

import (
	"context"
	"errors"

	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/statemachine"
)

// Log is a Log Layer that passes each call to another Log Layer, and stops
// the process through a Halter when that Log Layer could not make a write
// durable, or could not read committed data correctly. Run also stops the
// process when it ends for another reason than the end of its context or
// Close: then the State Machine refused a committed entry, or the Log Layer
// has a defect.
//
// The call that stops the process does not return while the process ends.
// So no caller sees the error, and no caller can try the operation again.
type Log struct {
	log loglayer.Log
	h   *Halter
}

var _ loglayer.Log = (*Log)(nil)

// NewLog returns a Log Layer that passes each call to l, and stops the
// process through h.
func NewLog(l loglayer.Log, h *Halter) *Log { return &Log{log: l, h: h} }

// stopOnFatal stops the process when err is fatal, and returns err
// otherwise.
func (l *Log) stopOnFatal(ctx context.Context, err error) error {
	if err != nil && Fatal(err) {
		return l.h.Stop(ctx, err)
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
	return l.h.Stop(ctx, err)
}

func (l *Log) SaveSnapshot(s statemachine.Snapshot) error {
	return l.stopOnFatal(context.Background(), l.log.SaveSnapshot(s))
}

func (l *Log) Close() error {
	return l.stopOnFatal(context.Background(), l.log.Close())
}
