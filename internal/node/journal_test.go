package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/osmiadb/osmia/internal/halt"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/logging"
	"github.com/osmiadb/osmia/internal/loglayer"
)

// exits records the calls of the exit function of a Halter.
type exits struct {
	mu    sync.Mutex
	codes []int
}

func (e *exits) exit(code int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.codes = append(e.codes, code)
}

func (e *exits) got() []int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]int(nil), e.codes...)
}

// newHalter returns a Halter that writes to b at the level debug, and the
// record of its exits.
func newHalter(b *bytes.Buffer) (*halt.Halter, *exits) {
	e := &exits{}
	return halt.New(logging.New(b, slog.LevelDebug), e.exit), e
}

// noMachine is a State Machine that applies nothing.
type noMachine struct{}

func (noMachine) AppliedLSN() logentry.LSN         { return 0 }
func (noMachine) Apply(logentry.LSN, []byte) error { return nil }

// failingLog is a Log Layer whose calls return the errors of its fields.
type failingLog struct {
	appendErr, waitErr, runErr, checkpointErr, closeErr error
}

func (l *failingLog) Append(context.Context, []byte) (logentry.LSN, error) {
	if l.appendErr != nil {
		return 0, l.appendErr
	}
	return 1, nil
}
func (l *failingLog) WaitCommitted(context.Context, logentry.LSN) error { return l.waitErr }
func (l *failingLog) CommittedLSN() logentry.LSN                        { return 0 }
func (l *failingLog) Run(ctx context.Context, _ loglayer.StateMachine) error {
	if l.runErr != nil {
		return l.runErr
	}
	<-ctx.Done()
	return ctx.Err()
}
func (l *failingLog) Checkpointed(logentry.LSN) error { return l.checkpointErr }
func (l *failingLog) Close() error                    { return l.closeErr }

func TestStopOnFailureStopsOnAFailedWriteAndOnCorruptedData(t *testing.T) {
	writeFailed := fmt.Errorf("sync: %w", loglayer.ErrWriteFailed)
	corrupted := fmt.Errorf("read: %w", loglayer.ErrDataCorrupted)
	refused := errors.New("pass the entry at LSN 3 to the state machine: the leader time goes back")
	cases := []struct {
		name  string
		log   *failingLog
		call  func(ctx context.Context, l loglayer.Log) error
		event string
	}{
		{"Append after a failed write", &failingLog{appendErr: writeFailed}, func(ctx context.Context, l loglayer.Log) error {
			_, err := l.Append(ctx, []byte("x"))
			return err
		}, "write_failed"},
		{"WaitCommitted after a failed write", &failingLog{waitErr: writeFailed}, func(ctx context.Context, l loglayer.Log) error {
			return l.WaitCommitted(ctx, 1)
		}, "write_failed"},
		{"Run on corrupted data", &failingLog{runErr: corrupted}, func(ctx context.Context, l loglayer.Log) error {
			return l.Run(ctx, noMachine{})
		}, "data_corrupted"},
		{"Run after the state machine refused an entry", &failingLog{runErr: refused}, func(ctx context.Context, l loglayer.Log) error {
			return l.Run(ctx, noMachine{})
		}, "bug_detected"},
		{"Checkpointed after a failed write", &failingLog{checkpointErr: writeFailed}, func(_ context.Context, l loglayer.Log) error {
			return l.Checkpointed(1)
		}, "write_failed"},
		{"Close after a failed write", &failingLog{closeErr: writeFailed}, func(_ context.Context, l loglayer.Log) error {
			return l.Close()
		}, "write_failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var b bytes.Buffer
			h, e := newHalter(&b)
			err := c.call(t.Context(), StopOnFailure(c.log, h.Stop))
			if got := e.got(); len(got) != 1 || got[0] != 1 {
				t.Fatalf("the call exited with %v, want exit(1) once", got)
			}
			if he, ok := errors.AsType[*halt.Error](err); !ok || he.Event != c.event {
				t.Errorf("the call returned %v, want the *halt.Error of %s", err, c.event)
			}
			if !strings.Contains(b.String(), `"event":"`+c.event+`"`) {
				t.Errorf("the call wrote %s, want the line of %s", b.String(), c.event)
			}
		})
	}
}

func TestStopOnFailurePassesTheErrorsAfterWhichTheProcessKeepsRunning(t *testing.T) {
	tooLarge := errors.New("append an entry of 2000 bytes: the WAL takes entries of at most 1000 bytes")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	cases := []struct {
		name string
		log  *failingLog
		call func(l loglayer.Log) error
		want error
	}{
		{"Append of a too large entry", &failingLog{appendErr: tooLarge}, func(l loglayer.Log) error {
			_, err := l.Append(t.Context(), []byte("x"))
			return err
		}, tooLarge},
		{"WaitCommitted after the end of its context", &failingLog{waitErr: context.Canceled}, func(l loglayer.Log) error {
			return l.WaitCommitted(canceled, 1)
		}, context.Canceled},
		{"Run after the end of its context", &failingLog{}, func(l loglayer.Log) error {
			return l.Run(canceled, noMachine{})
		}, context.Canceled},
		{"Run after Close", &failingLog{runErr: loglayer.ErrClosed}, func(l loglayer.Log) error {
			return l.Run(t.Context(), noMachine{})
		}, loglayer.ErrClosed},
		{"Close of a closed log layer", &failingLog{closeErr: loglayer.ErrClosed}, func(l loglayer.Log) error {
			return l.Close()
		}, loglayer.ErrClosed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var b bytes.Buffer
			h, e := newHalter(&b)
			if err := c.call(StopOnFailure(c.log, h.Stop)); !errors.Is(err, c.want) {
				t.Errorf("the call returned %v, want %v", err, c.want)
			}
			if got := e.got(); len(got) != 0 || b.Len() != 0 {
				t.Errorf("the call exited with %v and wrote %q, want no stop", got, b.String())
			}
		})
	}
}
