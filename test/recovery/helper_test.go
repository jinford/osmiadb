package recovery_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// eagerLog is a Log Layer whose Run passes the entries from the one after
// sm.AppliedLSN() up to LSN last, without a look at its context, and returns
// the error of the first entry that sm refuses. The methods other than Run
// are not implemented.
type eagerLog struct {
	loglayer.Log
	entries [][]byte
	last    statemachine.LSN
}

func (l *eagerLog) Run(_ context.Context, sm loglayer.StateMachine) error {
	for lsn := sm.AppliedLSN() + 1; lsn <= l.last; lsn++ {
		if err := sm.Apply(lsn, l.entries[lsn-1]); err != nil {
			return err
		}
	}
	return nil
}

// TestRunToAcceptsTheEntryAfterTheTarget runs a Log Layer that passes the
// entry after the target at once, before it sees the end of its context.
// The run reached its target, so runTo succeeds every time.
func TestRunToAcceptsTheEntryAfterTheTarget(t *testing.T) {
	const target, runs = 3, 1000
	l := &eagerLog{entries: entries(t, target+1), last: target + 1}
	for i := range runs {
		m := openMachine(t, vfs.NewMem(), "m")
		if _, err := tryRunTo(t.Context(), l, m, target); err != nil {
			t.Fatalf("run %d of %d: %v", i+1, runs, err)
		}
		if m.AppliedLSN() != target {
			t.Fatalf("run %d of %d: the state machine has the entries up to LSN %d, want LSN %d", i+1, runs, m.AppliedLSN(), target)
		}
		closeMachine(t, m)
	}
}

// TestRunToReportsARunThatStopsBeforeTheTarget runs a Log Layer that stops
// before the target. runTo reports it.
func TestRunToReportsARunThatStopsBeforeTheTarget(t *testing.T) {
	const target = 3
	l := &eagerLog{entries: entries(t, target), last: target - 1}
	m := openMachine(t, vfs.NewMem(), "m")
	defer closeMachine(t, m)
	_, err := tryRunTo(t.Context(), l, m, target)
	if err == nil || !strings.Contains(err.Error(), "Run returned before the state machine reached LSN 3") {
		t.Fatalf("tryRunTo returned %v, want an error that Run returned before LSN 3", err)
	}
}
