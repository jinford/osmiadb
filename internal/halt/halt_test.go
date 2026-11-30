package halt_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/gen/internalv1"
	"github.com/osmiadb/osmia/internal/halt"
	"github.com/osmiadb/osmia/internal/logging"
	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/testworkers"
	"github.com/osmiadb/osmia/internal/vfs"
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

// line is one log line, decoded.
type line map[string]any

// lines decodes the log lines in b.
func lines(t *testing.T, b *bytes.Buffer) []line {
	t.Helper()
	var out []line
	s := bufio.NewScanner(bytes.NewReader(b.Bytes()))
	for s.Scan() {
		var l line
		if err := json.Unmarshal(s.Bytes(), &l); err != nil {
			t.Fatalf("log line %q is not JSON: %v", s.Text(), err)
		}
		out = append(out, l)
	}
	return out
}

// newHalter returns a Halter that writes to b at the level debug, and the
// record of its exits.
func newHalter(b *bytes.Buffer) (*halt.Halter, *exits) {
	e := &exits{}
	return halt.New(logging.New(b, slog.LevelDebug), e.exit), e
}

// unknownEffect returns the error of an entry with an effect of a kind that
// this build does not know.
func unknownEffect(t *testing.T) error {
	t.Helper()
	data, err := proto.Marshal(&internalv1.Entry{LeaderTime: timestamppb.Now(), Effects: []*internalv1.Effect{{}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = statemachine.DecodeEntry(1, data)
	if err == nil {
		t.Fatal("DecodeEntry of an effect with no kind succeeded")
	}
	return fmt.Errorf("pass the entry at LSN 1 to the state machine: %w", err)
}

func TestStopWritesTheLineOfTheCaseAndExitsWith1(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		event string
	}{{
		name:  "a failed sync",
		err:   fmt.Errorf("sync the WAL segment s: %w", errors.Join(loglayer.ErrWriteFailed, syscall.EIO)),
		event: "write_failed",
	}, {
		name:  "a write with an I/O error",
		err:   fmt.Errorf("write a frame: %w", errors.Join(loglayer.ErrWriteFailed, syscall.ENOSPC)),
		event: "write_failed",
	}, {
		name:  "a write that did not return",
		err:   &fs.PathError{Op: "sync", Path: "/d/wal/1.wal", Err: fmt.Errorf("%w within 1m0s", vfs.ErrStalled)},
		event: "write_stalled",
	}, {
		name:  "a checksum that does not match",
		err:   fmt.Errorf("open the WAL: %w", errors.Join(loglayer.ErrDataCorrupted, errors.New("the checksum of the frame payload does not match"))),
		event: "data_corrupted",
	}, {
		name:  "a read with an I/O error",
		err:   fmt.Errorf("read a frame: %w", errors.Join(loglayer.ErrDataCorrupted, syscall.EIO)),
		event: "data_corrupted",
	}, {
		name:  "an effect of a kind that this build does not know",
		err:   unknownEffect(t),
		event: "data_corrupted",
	}, {
		name:  "a defect",
		err:   errors.New("the phase moved back"),
		event: "bug_detected",
	}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var b bytes.Buffer
			h, e := newHalter(&b)
			err := h.Stop(t.Context(), c.err)
			if got := e.got(); len(got) != 1 || got[0] != 1 {
				t.Fatalf("Stop called exit with %v, want exit(1) once", got)
			}
			if he, ok := errors.AsType[*halt.Error](err); !ok || he.Event != c.event || !errors.Is(err, c.err) {
				t.Errorf("Stop returned %#v, want a *halt.Error of %s that wraps the error", err, c.event)
			}
			ls := lines(t, &b)
			var errorLines []line
			for _, l := range ls {
				if l["level"] == "error" {
					errorLines = append(errorLines, l)
				}
			}
			if len(errorLines) != 1 || errorLines[0]["event"] != c.event {
				t.Fatalf("Stop wrote the error lines %v, want 1 line of %s", errorLines, c.event)
			}
			if last := ls[len(ls)-1]; last["event"] != c.event {
				t.Errorf("the last line is %v, want the line of %s", last, c.event)
			}
			if len(ls) != 1 {
				t.Errorf("Stop wrote %v, want only the line of %s", ls, c.event)
			}
			if errorLines[0]["error"] != c.err.Error() {
				t.Errorf("the line of %s has the error %v, want %q", c.event, errorLines[0]["error"], c.err)
			}
		})
	}
}

// failingWriter is an output whose writes fail.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, syscall.EIO }

func TestStopExitsWith4WithoutTheLine(t *testing.T) {
	cause := fmt.Errorf("sync: %w", loglayer.ErrWriteFailed)
	t.Run("an output that blocks", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// Nothing reads the pipe, so the write of the line blocks.
			r, w := io.Pipe()
			e := &exits{}
			h := halt.New(logging.New(w, slog.LevelDebug), e.exit)
			start := clock.Real{}.Now()
			err := h.Stop(t.Context(), cause)
			if waited := (clock.Real{}).Now().Sub(start); waited != halt.LineLimit {
				t.Errorf("Stop waited %s for the line, want %s", waited, halt.LineLimit)
			}
			if got := e.got(); len(got) != 1 || got[0] != 4 {
				t.Errorf("Stop called exit with %v, want exit(4) once", got)
			}
			if he, ok := errors.AsType[*halt.Error](err); !ok || he.Event != "write_failed" {
				t.Errorf("Stop returned %v, want the *halt.Error of write_failed", err)
			}
			// The write fails then, and its goroutine ends.
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("an output that fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := &exits{}
			h := halt.New(logging.New(failingWriter{}, slog.LevelDebug), e.exit)
			start := clock.Real{}.Now()
			_ = h.Stop(t.Context(), cause)
			if waited := (clock.Real{}).Now().Sub(start); waited != 0 {
				t.Errorf("Stop waited %s after the write of the line failed, want no wait", waited)
			}
			if got := e.got(); len(got) != 1 || got[0] != 4 {
				t.Errorf("Stop called exit with %v, want exit(4) once", got)
			}
		})
	})
}

func TestStopWritesOnlyTheFirstLine(t *testing.T) {
	var b bytes.Buffer
	h, e := newHalter(&b)
	errs := make([]error, 8)
	calls := testworkers.Start(len(errs), func(i int) error {
		errs[i] = h.Stop(t.Context(), fmt.Errorf("read %d: %w", i, loglayer.ErrDataCorrupted))
		return nil
	})
	if err := calls.Wait(); err != nil {
		t.Fatal(err)
	}
	later := h.Stop(t.Context(), fmt.Errorf("sync: %w", loglayer.ErrWriteFailed))
	if got := e.got(); len(got) != 1 {
		t.Fatalf("9 calls of Stop called exit %v, want once", got)
	}
	var stopped int
	for _, l := range lines(t, &b) {
		if l["level"] == "error" {
			stopped++
		}
	}
	if stopped != 1 {
		t.Errorf("9 calls of Stop wrote %d error lines, want 1:\n%s", stopped, b.String())
	}
	first, ok := errors.AsType[*halt.Error](later)
	if !ok || first.Event != "data_corrupted" {
		t.Fatalf("a call of Stop after the first stop returned %v, want the *halt.Error of the first stop", later)
	}
	for i, err := range errs {
		if got, ok := errors.AsType[*halt.Error](err); !ok || got != first {
			t.Errorf("call %d of Stop returned %v, want the error of the first stop %v", i, err, first)
		}
	}
}

func TestFatal(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("sync: %w", loglayer.ErrWriteFailed), true},
		{fmt.Errorf("read: %w", loglayer.ErrDataCorrupted), true},
		{unknownEffect(t), true},
		{loglayer.ErrClosed, false},
		{context.Canceled, false},
		{errors.New("append an entry of 2000 bytes: the WAL takes entries of at most 1000 bytes"), false},
	}
	for _, c := range cases {
		if got := halt.Fatal(c.err); got != c.want {
			t.Errorf("Fatal(%q) = %t, want %t", c.err, got, c.want)
		}
	}
}

// noMachine is a State Machine that applies nothing.
type noMachine struct{}

func (noMachine) AppliedLSN() statemachine.LSN         { return 0 }
func (noMachine) Restore(statemachine.Snapshot) error  { return nil }
func (noMachine) Apply(statemachine.LSN, []byte) error { return nil }

// failingLog is a Log Layer whose calls return the errors of its fields.
type failingLog struct {
	appendErr, waitErr, runErr, snapErr, closeErr error
}

func (l *failingLog) Append(context.Context, []byte) (statemachine.LSN, error) {
	if l.appendErr != nil {
		return 0, l.appendErr
	}
	return 1, nil
}
func (l *failingLog) WaitCommitted(context.Context, statemachine.LSN) error { return l.waitErr }
func (l *failingLog) CommittedLSN() statemachine.LSN                        { return 0 }
func (l *failingLog) Run(ctx context.Context, _ loglayer.StateMachine) error {
	if l.runErr != nil {
		return l.runErr
	}
	<-ctx.Done()
	return ctx.Err()
}
func (l *failingLog) SaveSnapshot(statemachine.Snapshot) error { return l.snapErr }
func (l *failingLog) Close() error                             { return l.closeErr }

func TestLogStopsOnAFailedWriteAndOnCorruptedData(t *testing.T) {
	writeFailed := fmt.Errorf("sync: %w", loglayer.ErrWriteFailed)
	corrupted := fmt.Errorf("read: %w", loglayer.ErrDataCorrupted)
	refused := errors.New("pass the entry at LSN 3 to the state machine: the leader time goes back")
	cases := []struct {
		name  string
		log   *failingLog
		call  func(ctx context.Context, l *halt.Log) error
		event string
	}{
		{"Append after a failed write", &failingLog{appendErr: writeFailed}, func(ctx context.Context, l *halt.Log) error {
			_, err := l.Append(ctx, []byte("x"))
			return err
		}, "write_failed"},
		{"WaitCommitted after a failed write", &failingLog{waitErr: writeFailed}, func(ctx context.Context, l *halt.Log) error {
			return l.WaitCommitted(ctx, 1)
		}, "write_failed"},
		{"Run on corrupted data", &failingLog{runErr: corrupted}, func(ctx context.Context, l *halt.Log) error {
			return l.Run(ctx, noMachine{})
		}, "data_corrupted"},
		{"Run after the state machine refused an entry", &failingLog{runErr: refused}, func(ctx context.Context, l *halt.Log) error {
			return l.Run(ctx, noMachine{})
		}, "bug_detected"},
		{"SaveSnapshot after a failed write", &failingLog{snapErr: writeFailed}, func(_ context.Context, l *halt.Log) error {
			return l.SaveSnapshot(statemachine.Snapshot{LSN: 1})
		}, "write_failed"},
		{"Close after a failed write", &failingLog{closeErr: writeFailed}, func(_ context.Context, l *halt.Log) error {
			return l.Close()
		}, "write_failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var b bytes.Buffer
			h, e := newHalter(&b)
			err := c.call(t.Context(), halt.NewLog(c.log, h))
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

func TestLogPassesTheErrorsAfterWhichTheProcessKeepsRunning(t *testing.T) {
	tooLarge := errors.New("append an entry of 2000 bytes: the WAL takes entries of at most 1000 bytes")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	cases := []struct {
		name string
		log  *failingLog
		call func(l *halt.Log) error
		want error
	}{
		{"Append of a too large entry", &failingLog{appendErr: tooLarge}, func(l *halt.Log) error {
			_, err := l.Append(t.Context(), []byte("x"))
			return err
		}, tooLarge},
		{"WaitCommitted after the end of its context", &failingLog{waitErr: context.Canceled}, func(l *halt.Log) error {
			return l.WaitCommitted(canceled, 1)
		}, context.Canceled},
		{"Run after the end of its context", &failingLog{}, func(l *halt.Log) error {
			return l.Run(canceled, noMachine{})
		}, context.Canceled},
		{"Run after Close", &failingLog{runErr: loglayer.ErrClosed}, func(l *halt.Log) error {
			return l.Run(t.Context(), noMachine{})
		}, loglayer.ErrClosed},
		{"Close of a closed log layer", &failingLog{closeErr: loglayer.ErrClosed}, func(l *halt.Log) error {
			return l.Close()
		}, loglayer.ErrClosed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var b bytes.Buffer
			h, e := newHalter(&b)
			if err := c.call(halt.NewLog(c.log, h)); !errors.Is(err, c.want) {
				t.Errorf("the call returned %v, want %v", err, c.want)
			}
			if got := e.got(); len(got) != 0 || b.Len() != 0 {
				t.Errorf("the call exited with %v and wrote %q, want no stop", got, b.String())
			}
		})
	}
}
