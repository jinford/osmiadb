package logtest_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/loglayer/logtest"
	"github.com/osmiadb/osmia/internal/loglayer/mem"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/testworkers"
)

// errEnd is the error with which a script ends its Run by itself.
var errEnd = errors.New("the log layer of the test ends its Run")

// errApply is the error of a machine for the entry that it refuses.
var errApply = errors.New("the state machine of the test refuses the entry")

// script is a Log Layer with only Run. Run passes the entries after the state
// of the State Machine, up to the entry at last, and then ends as the fields
// say. The entries have no data.
type script struct {
	loglayer.Log
	// snapshot, when it is after the state of the State Machine, makes Run
	// pass a snapshot at this LSN first.
	snapshot statemachine.LSN
	// last is the LSN of the last entry that Run passes.
	last statemachine.LSN
	// eager makes Run pass every entry without a look at its context. A Run
	// that is not eager returns the error of its context before an entry
	// when the context has ended.
	eager bool
	// end is the error that Run returns after the entry at last. With nil,
	// Run waits for the end of its context, and returns its error.
	end error
	// noError makes Run return nil after the entry at last. A Log Layer that
	// keeps its promises never does that.
	noError bool
}

func (l *script) Run(ctx context.Context, sm loglayer.StateMachine) error {
	if l.snapshot > sm.AppliedLSN() {
		if err := sm.Restore(statemachine.Snapshot{LSN: l.snapshot}); err != nil {
			return err
		}
	}
	for lsn := sm.AppliedLSN() + 1; lsn <= l.last; lsn++ {
		if !l.eager && ctx.Err() != nil {
			return ctx.Err()
		}
		if err := sm.Apply(lsn, nil); err != nil {
			return err
		}
	}
	if l.noError {
		return nil
	}
	if l.end != nil {
		return l.end
	}
	<-ctx.Done()
	return ctx.Err()
}

// machine is a State Machine that keeps only the LSN of its last entry. It
// refuses the entry at failAt.
type machine struct {
	failAt statemachine.LSN

	mu      sync.Mutex
	applied statemachine.LSN
}

func (m *machine) AppliedLSN() statemachine.LSN {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applied
}

func (m *machine) Restore(s statemachine.Snapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.applied = s.LSN
	return nil
}

func (m *machine) Apply(lsn statemachine.LSN, _ []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if lsn == m.failAt {
		return errApply
	}
	m.applied = lsn
	return nil
}

// stop stops r at the end of the test, and fails the test unless Run then
// returned the error of its context.
func stop(t *testing.T, r *logtest.Run) {
	t.Helper()
	if err := r.Stop(); !errors.Is(err, context.Canceled) {
		t.Errorf("Stop = %v, want %v", err, context.Canceled)
	}
}

// appendCommitted appends n entries to l, and waits until each is committed.
func appendCommitted(t *testing.T, l loglayer.Log, n int) {
	t.Helper()
	for range n {
		lsn, err := l.Append(t.Context(), []byte("entry"))
		if err != nil {
			t.Fatalf("Append: %v", err)
		}
		if err := l.WaitCommitted(t.Context(), lsn); err != nil {
			t.Fatalf("WaitCommitted(%d): %v", lsn, err)
		}
	}
}

func TestRunToStopsAtTheTarget(t *testing.T) {
	for name, l := range map[string]*script{
		"a log layer that looks at its context before each entry":                               {last: 5},
		"a log layer that passes the entry after the target at once":                            {last: 5, eager: true},
		"a log layer that passes a snapshot at the target, and the entry after it at once":      {snapshot: 3, last: 5, eager: true},
		"a log layer that passes a snapshot before the target, and looks at its context before": {snapshot: 2, last: 5},
	} {
		t.Run(name, func(t *testing.T) {
			m := &machine{}
			if err := logtest.RunTo(t.Context(), l, m, 3); err != nil {
				t.Fatalf("RunTo(3) = %v, want nil", err)
			}
			if got := m.AppliedLSN(); got != 3 {
				t.Errorf("the state machine has the entries up to LSN %d, want LSN 3", got)
			}
		})
	}
}

func TestRunToDoesNotRunWhenTheStateMachineHasTheTarget(t *testing.T) {
	for _, applied := range []statemachine.LSN{3, 4} {
		m := &machine{applied: applied}
		// Run of this Log Layer would refuse a state machine ahead of it.
		if err := logtest.RunTo(t.Context(), &script{last: 2, end: errEnd}, m, 3); err != nil {
			t.Errorf("RunTo(3) with the entries up to LSN %d = %v, want nil", applied, err)
		}
		if got := m.AppliedLSN(); got != applied {
			t.Errorf("the state machine has the entries up to LSN %d, want LSN %d", got, applied)
		}
	}
}

func TestRunToReportsARunThatEndsBeforeTheTarget(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		l    *script
		m    *machine
		// want is in the chain of the error.
		want error
		// applied is the LSN of the last entry of the state machine after
		// the run.
		applied statemachine.LSN
	}{
		{"the log layer ends its Run", t.Context(), &script{last: 2, end: errEnd}, &machine{}, errEnd, 2},
		{"the state machine refuses an entry", t.Context(), &script{last: 5}, &machine{failAt: 2}, errApply, 1},
		{"the context of the caller has ended", canceled, &script{last: 5}, &machine{}, context.Canceled, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := logtest.RunTo(tc.ctx, tc.l, tc.m, 3)
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), "before the state machine reached LSN 3") {
				t.Errorf("RunTo(3) = %v, want an error with %q that says that Run returned before LSN 3", err, tc.want)
			}
			if got := tc.m.AppliedLSN(); got != tc.applied {
				t.Errorf("the state machine has the entries up to LSN %d, want LSN %d", got, tc.applied)
			}
		})
	}
}

func TestRunToReportsARunThatReturnsNoErrorBeforeTheTarget(t *testing.T) {
	m := &machine{}
	err := logtest.RunTo(t.Context(), &script{last: 2, noError: true}, m, 3)
	if err == nil || !strings.Contains(err.Error(), "before the state machine reached LSN 3") || !strings.Contains(err.Error(), "no error") {
		t.Errorf("RunTo(3) = %v, want an error that says that Run returned no error before LSN 3", err)
	}
	if got := m.AppliedLSN(); got != 2 {
		t.Errorf("the state machine has the entries up to LSN %d, want LSN 2", got)
	}
}

func TestRunToReportsAnErrorOfRunAfterTheTarget(t *testing.T) {
	m := &machine{}
	err := logtest.RunTo(t.Context(), &script{last: 3, end: errEnd}, m, 3)
	if !errors.Is(err, errEnd) || !strings.Contains(err.Error(), "after the state machine reached LSN 3") {
		t.Errorf("RunTo(3) = %v, want an error with %q that says that Run returned after LSN 3", err, errEnd)
	}
}

func TestRunToEndsARunThatPassesNoEntryAfter30Seconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &machine{}
		err := logtest.RunTo(t.Context(), &script{last: 1}, m, 3)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "more than 30s") || !strings.Contains(err.Error(), "up to LSN 1") {
			t.Errorf("RunTo(3) = %v, want an error that says that the wait took more than 30s with the entries up to LSN 1", err)
		}
	})
}

func TestWaitAppliedWaitsForTheEntriesThatCommitWhileRunRuns(t *testing.T) {
	l := mem.New()
	appendCommitted(t, l, 2)
	m := &machine{}
	r := logtest.Start(t.Context(), l, m)
	if err := r.WaitApplied(t.Context(), 2); err != nil {
		t.Fatalf("WaitApplied(2) = %v, want nil", err)
	}
	// Each of the callers waits for another entry, and the entries commit
	// while they wait.
	waits := testworkers.Start(8, func(i int) error {
		lsn := statemachine.LSN(3 + i)
		if err := r.WaitApplied(t.Context(), lsn); err != nil {
			return fmt.Errorf("WaitApplied(%d) = %w, want nil", lsn, err)
		}
		return nil
	})
	appendCommitted(t, l, 8)
	if err := waits.Wait(); err != nil {
		t.Error(err)
	}
	if got := m.AppliedLSN(); got != 10 {
		t.Errorf("the state machine has the entries up to LSN %d, want LSN 10", got)
	}
	stop(t, r)
}

// TestWaitAppliedTakesTheEntriesOfARunThatReturned starts the wait after Run
// passed the entries and returned. The State Machine has the entries, so the
// wait for them does not fail, and the wait for a later entry does.
func TestWaitAppliedTakesTheEntriesOfARunThatReturned(t *testing.T) {
	for name, l := range map[string]*script{
		"entries":             {last: 3, end: errEnd},
		"a snapshot":          {snapshot: 3, last: 3, end: errEnd},
		"a snapshot, entries": {snapshot: 1, last: 3, end: errEnd},
	} {
		t.Run(name, func(t *testing.T) {
			r := logtest.Start(t.Context(), l, &machine{})
			if err := r.Wait(t.Context()); !errors.Is(err, errEnd) {
				t.Fatalf("Wait = %v, want %v", err, errEnd)
			}
			if err := r.WaitApplied(t.Context(), 3); err != nil {
				t.Errorf("WaitApplied(3) after Run returned = %v, want nil", err)
			}
			err := r.WaitApplied(t.Context(), 4)
			if !errors.Is(err, logtest.ErrStopped) || !errors.Is(err, errEnd) || !strings.Contains(err.Error(), "up to LSN 4; it has the entries up to LSN 3") {
				t.Errorf("WaitApplied(4) after Run returned = %v, want an error with %q and %q that names LSN 4 and LSN 3", err, logtest.ErrStopped, errEnd)
			}
			if err := r.Stop(); !errors.Is(err, errEnd) {
				t.Errorf("Stop after Run returned = %v, want %v", err, errEnd)
			}
		})
	}
}

func TestWaitAppliedDoesNotCountAnEntryThatTheStateMachineRefused(t *testing.T) {
	r := logtest.Start(t.Context(), &script{last: 3}, &machine{failAt: 2})
	if err := r.WaitApplied(t.Context(), 1); err != nil {
		t.Errorf("WaitApplied(1) = %v, want nil", err)
	}
	err := r.WaitApplied(t.Context(), 2)
	if !errors.Is(err, logtest.ErrStopped) || !errors.Is(err, errApply) || !strings.Contains(err.Error(), "it has the entries up to LSN 1") {
		t.Errorf("WaitApplied(2) = %v, want an error with %q and %q that names LSN 1", err, logtest.ErrStopped, errApply)
	}
}

func TestWaitAppliedEndsWithItsContext(t *testing.T) {
	r := logtest.Start(t.Context(), &script{last: 1}, &machine{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// The State Machine gets the entry at LSN 1, also when the context of
	// the wait has ended.
	if err := r.WaitApplied(t.Context(), 1); err != nil {
		t.Fatalf("WaitApplied(1) = %v, want nil", err)
	}
	if err := r.WaitApplied(ctx, 1); err != nil {
		t.Errorf("WaitApplied(1) with a context that ended = %v, want nil", err)
	}
	err := r.WaitApplied(ctx, 2)
	if !errors.Is(err, context.Canceled) || errors.Is(err, logtest.ErrStopped) || !strings.Contains(err.Error(), "up to LSN 1, want up to LSN 2") {
		t.Errorf("WaitApplied(2) with a context that ended = %v, want an error with %q that names LSN 1 and LSN 2", err, context.Canceled)
	}
	if err := r.Wait(ctx); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "Run did not return") {
		t.Errorf("Wait with a context that ended = %v, want an error with %q that says that Run did not return", err, context.Canceled)
	}
	stop(t, r)
}

func TestTheWaitsEndAfter30Seconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := logtest.Start(t.Context(), &script{last: 1}, &machine{})
		err := r.WaitApplied(t.Context(), 2)
		if err == nil || errors.Is(err, logtest.ErrStopped) || !strings.Contains(err.Error(), "up to LSN 1, want up to LSN 2: the wait took more than 30s") {
			t.Errorf("WaitApplied(2) = %v, want an error that says that the wait took more than 30s with the entries up to LSN 1", err)
		}
		if err := r.Wait(t.Context()); err == nil || !strings.Contains(err.Error(), "Run did not return: the wait took more than 30s") {
			t.Errorf("Wait = %v, want an error that says that Run did not return in 30s", err)
		}
		stop(t, r)
	})
}

func TestWaitReturnsTheErrorOfARunThatEndsByItself(t *testing.T) {
	l := mem.New()
	appendCommitted(t, l, 1)
	r := logtest.Start(t.Context(), l, &machine{})
	if err := r.WaitApplied(t.Context(), 1); err != nil {
		t.Fatalf("WaitApplied(1) = %v, want nil", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := r.Wait(t.Context()); !errors.Is(err, loglayer.ErrClosed) {
		t.Errorf("Wait after Close = %v, want %v", err, loglayer.ErrClosed)
	}
}

func TestStopEndsTheRunAndReturnsItsError(t *testing.T) {
	r := logtest.Start(t.Context(), mem.New(), &machine{})
	for range 2 {
		if err := r.Stop(); !errors.Is(err, context.Canceled) {
			t.Errorf("Stop = %v, want %v", err, context.Canceled)
		}
	}
	if err := r.Wait(t.Context()); !errors.Is(err, context.Canceled) {
		t.Errorf("Wait after Stop = %v, want %v", err, context.Canceled)
	}
}
