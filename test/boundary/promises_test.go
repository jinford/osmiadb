package boundary_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/statemachine"
)

// TestAssignsLSNsInTheOrderOfReceipt checks that the Log Layer gives the
// entries LSNs in the order in which it receives them.
func TestAssignsLSNsInTheOrderOfReceipt(t *testing.T) {
	forEachLogLayer(t, func(t *testing.T, ll logLayer) {
		t.Run("one caller", func(t *testing.T) {
			l := ll.openLog(t)
			for i := 1; i <= 5; i++ {
				if got := mustAppend(t, l, payload(i)); got != statemachine.LSN(i) {
					t.Fatalf("Append of entry %d returned LSN %d, want %d", i, got, i)
				}
			}
			r := newRecorder(t, l, 0)
			ru := start(t, l, r)
			r.wait(t, ru, 5)
			ru.stopCanceled(t)
			r.checkEvents(t, appliedFrom(1, payloads(1, 5)))
		})

		t.Run("many callers at once", func(t *testing.T) {
			const callers, each = 8, 50
			l := ll.openLog(t)
			// got[c] holds the LSNs that Append returned to caller c, in the
			// order of its calls.
			got := make([][]statemachine.LSN, callers)
			data := func(c, i int) []byte { return fmt.Appendf(nil, "caller %d entry %d", c, i) }
			var wg sync.WaitGroup
			errs := make(chan error, callers)
			for c := range callers {
				wg.Go(func() {
					for i := range each {
						lsn, err := l.Append(t.Context(), data(c, i))
						if err != nil {
							errs <- fmt.Errorf("caller %d: Append of entry %d: %w", c, i, err)
							return
						}
						got[c] = append(got[c], lsn)
					}
				})
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				t.Fatal(err)
			}
			// want holds the data of each LSN. Each caller gets increasing
			// LSNs, and no two entries get the same LSN.
			want := make([][]byte, callers*each)
			for c, lsns := range got {
				for i, lsn := range lsns {
					if i > 0 && lsn <= lsns[i-1] {
						t.Fatalf("caller %d got LSN %d for entry %d after LSN %d for entry %d", c, lsn, i, lsns[i-1], i-1)
					}
					if lsn < 1 || int(lsn) > len(want) || want[lsn-1] != nil {
						t.Fatalf("caller %d got LSN %d for entry %d, want a new LSN from 1 to %d", c, lsn, i, len(want))
					}
					want[lsn-1] = data(c, i)
				}
			}
			r := newRecorder(t, l, 0)
			ru := start(t, l, r)
			r.wait(t, ru, statemachine.LSN(len(want)))
			ru.stopCanceled(t)
			r.checkEvents(t, appliedFrom(1, want))
		})
	})
}

// TestKeepsCommittedEntries checks that the Log Layer does not lose an entry
// that it reported as committed.
func TestKeepsCommittedEntries(t *testing.T) {
	forEachLogLayer(t, func(t *testing.T, ll logLayer) {
		t.Run("while the log layer stays open", func(t *testing.T) {
			l := ll.openLog(t)
			// The caller uses its buffer again after Append. The entry keeps
			// the bytes that Append got.
			buf := []byte("entry 1")
			appendCommitted(t, l, buf)
			copy(buf, "changed")
			appendCommitted(t, l, payloads(2, 4)...)
			if got := l.CommittedLSN(); got != 4 {
				t.Errorf("CommittedLSN = %d, want 4", got)
			}
			first := newRecorder(t, l, 0)
			ru := start(t, l, first)
			first.wait(t, ru, 4)
			ru.stopCanceled(t)
			first.checkEvents(t, appliedFrom(1, payloads(1, 4)))

			// A second state machine gets every entry again, with the
			// entries that committed while no state machine ran.
			appendCommitted(t, l, payloads(5, 6)...)
			second := newRecorder(t, l, 0)
			ru = start(t, l, second)
			second.wait(t, ru, 6)
			ru.stopCanceled(t)
			second.checkEvents(t, appliedFrom(1, payloads(1, 6)))
		})

		t.Run("across a restart", func(t *testing.T) {
			if ll.restart == nil {
				t.Skipf("the log layer %s keeps nothing across a restart", ll.name)
			}
			l := ll.openLog(t)
			appendCommitted(t, l, payloads(1, 4)...)
			l = ll.restart(t, l)
			if got := l.CommittedLSN(); got != 4 {
				t.Errorf("CommittedLSN after the restart = %d, want 4", got)
			}
			if got := mustAppend(t, l, payload(5)); got != 5 {
				t.Errorf("Append after the restart returned LSN %d, want 5", got)
			}
			r := newRecorder(t, l, 0)
			ru := start(t, l, r)
			r.wait(t, ru, 5)
			ru.stopCanceled(t)
			r.checkEvents(t, appliedFrom(1, payloads(1, 5)))
		})
	})
}

// TestPassesOnlyCommittedEntriesInLSNOrderOnce checks that the Log Layer
// passes to the State Machine only the committed entries, in LSN order, each
// one once. The recorder reports an entry that is not committed when the Log
// Layer passes it, and an entry that is not the one after the last.
func TestPassesOnlyCommittedEntriesInLSNOrderOnce(t *testing.T) {
	forEachLogLayer(t, func(t *testing.T, ll logLayer) {
		t.Run("entries before and while it runs", func(t *testing.T) {
			const callers, each = 4, 25
			l := ll.openLog(t)
			appendCommitted(t, l, payloads(1, 3)...)
			r := newRecorder(t, l, 0)
			ru := start(t, l, r)
			var mu sync.Mutex
			want := make(map[statemachine.LSN][]byte)
			var wg sync.WaitGroup
			for c := range callers {
				wg.Go(func() {
					for i := range each {
						data := fmt.Appendf(nil, "caller %d entry %d", c, i)
						lsn, err := l.Append(t.Context(), data)
						if err != nil {
							t.Errorf("caller %d: Append of entry %d: %v", c, i, err)
							return
						}
						mu.Lock()
						want[lsn] = data
						mu.Unlock()
					}
				})
			}
			wg.Wait()
			last := statemachine.LSN(3 + callers*each)
			r.wait(t, ru, last)
			ru.stopCanceled(t)
			entries := payloads(1, 3)
			for lsn := statemachine.LSN(4); lsn <= last; lsn++ {
				entries = append(entries, want[lsn])
			}
			r.checkEvents(t, appliedFrom(1, entries))
		})

		t.Run("an entry that Append refused", func(t *testing.T) {
			l := ll.openLog(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if lsn, err := l.Append(ctx, []byte("refused")); err == nil {
				t.Fatalf("Append with an ended context returned LSN %d, want an error", lsn)
			}
			// The refused entry got no LSN, so the next entry gets LSN 1.
			if got := mustAppend(t, l, payload(1)); got != 1 {
				t.Fatalf("Append after the refused entry returned LSN %d, want 1", got)
			}
			if err := l.WaitCommitted(t.Context(), 1); err != nil {
				t.Fatalf("WaitCommitted(1): %v", err)
			}
			if got := l.CommittedLSN(); got != 1 {
				t.Errorf("CommittedLSN = %d, want 1", got)
			}
			r := newRecorder(t, l, 0)
			ru := start(t, l, r)
			r.wait(t, ru, 1)
			ru.stopCanceled(t)
			r.checkEvents(t, appliedFrom(1, payloads(1, 1)))
		})
	})
}

// TestStartsAStateMachineFromTheSnapshot checks that the Log Layer passes to
// a State Machine that starts the snapshot that it keeps and the entries
// after it, in the order in which a State Machine that ran from the start
// got them. A State Machine restarts with its own state, and a new one starts
// with the empty state.
func TestStartsAStateMachineFromTheSnapshot(t *testing.T) {
	snap := statemachine.Snapshot{LSN: 4, Data: []byte("state at LSN 4")}
	// setup appends 8 entries while a first state machine runs, and saves the
	// snapshot after the fourth. The first state machine gets every entry,
	// and no snapshot, because it is ahead of the snapshot.
	setup := func(t *testing.T, ll logLayer) loglayer.Log {
		l := ll.openLog(t)
		first := newRecorder(t, l, 0)
		ru := start(t, l, first)
		appendCommitted(t, l, payloads(1, 6)...)
		first.wait(t, ru, 6)
		if err := l.SaveSnapshot(snap); err != nil {
			t.Fatalf("SaveSnapshot: %v", err)
		}
		appendCommitted(t, l, payloads(7, 8)...)
		first.wait(t, ru, 8)
		ru.stopCanceled(t)
		first.checkEvents(t, appliedFrom(1, payloads(1, 8)))
		return l
	}
	fromSnapshot := slices.Concat([]event{restored(snap.LSN, snap.Data)}, appliedFrom(5, payloads(5, 8)))
	cases := []struct {
		name string
		// applied is the LSN up to which the state of the state machine
		// has the entries when it starts.
		applied statemachine.LSN
		want    []event
	}{
		{"a new state machine", 0, fromSnapshot},
		{"a state machine that restarts before the snapshot", 2, fromSnapshot},
		{"a state machine that restarts at the entry before the snapshot", 3, fromSnapshot},
		{"a state machine that restarts at the snapshot", 4, appliedFrom(5, payloads(5, 8))},
		{"a state machine that restarts after the snapshot", 6, appliedFrom(7, payloads(7, 8))},
		{"a state machine that restarts at the last entry", 8, nil},
	}
	forEachLogLayer(t, func(t *testing.T, ll logLayer) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				l := setup(t, ll)
				r := newRecorder(t, l, c.applied)
				ru := start(t, l, r)
				r.wait(t, ru, 8)
				// An entry that commits after the start passes after the
				// others.
				appendCommitted(t, l, payload(9))
				r.wait(t, ru, 9)
				ru.stopCanceled(t)
				r.checkEvents(t, slices.Concat(c.want, []event{applied(9, payload(9))}))
			})
		}

		t.Run("a new state machine across a restart", func(t *testing.T) {
			if ll.restart == nil {
				t.Skipf("the log layer %s keeps nothing across a restart", ll.name)
			}
			l := ll.restart(t, setup(t, ll))
			r := newRecorder(t, l, 0)
			ru := start(t, l, r)
			r.wait(t, ru, 8)
			ru.stopCanceled(t)
			r.checkEvents(t, fromSnapshot)
		})
	})
}

// TestFailsAsTheInterfaceSays checks the errors that loglayer.Log gives.
func TestFailsAsTheInterfaceSays(t *testing.T) {
	forEachLogLayer(t, func(t *testing.T, ll logLayer) {
		t.Run("WaitCommitted of an LSN that no entry has", func(t *testing.T) {
			l := ll.openLog(t)
			appendCommitted(t, l, payload(1))
			for _, lsn := range []statemachine.LSN{0, 2} {
				if err := l.WaitCommitted(t.Context(), lsn); err == nil {
					t.Errorf("WaitCommitted(%d) = nil, want an error", lsn)
				}
			}
		})

		t.Run("SaveSnapshot at an LSN that it cannot keep", func(t *testing.T) {
			l := ll.openLog(t)
			appendCommitted(t, l, payloads(1, 3)...)
			if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 4}); err == nil {
				t.Error("SaveSnapshot after the last committed LSN succeeded, want an error")
			}
			if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 0}); err == nil {
				t.Error("SaveSnapshot at LSN 0 succeeded, want an error")
			}
			if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 2}); err != nil {
				t.Fatalf("SaveSnapshot at LSN 2: %v", err)
			}
			for _, lsn := range []statemachine.LSN{1, 2} {
				if err := l.SaveSnapshot(statemachine.Snapshot{LSN: lsn}); err == nil {
					t.Errorf("SaveSnapshot at LSN %d after the snapshot at LSN 2 succeeded, want an error", lsn)
				}
			}
			// The failed calls changed nothing: a new state machine gets
			// the snapshot at LSN 2, and the entry after it.
			r := newRecorder(t, l, 0)
			ru := start(t, l, r)
			r.wait(t, ru, 3)
			ru.stopCanceled(t)
			r.checkEvents(t, []event{restored(2, nil), applied(3, payload(3))})
		})

		t.Run("a second Run while one runs", func(t *testing.T) {
			l := ll.openLog(t)
			appendCommitted(t, l, payload(1))
			r := newRecorder(t, l, 0)
			ru := start(t, l, r)
			r.wait(t, ru, 1)
			err := l.Run(t.Context(), newRecorder(t, l, 0))
			if err == nil || errors.Is(err, loglayer.ErrClosed) {
				t.Errorf("the second Run returned %v, want an error that is not ErrClosed", err)
			}
			ru.stopCanceled(t)
		})

		t.Run("Run with a state machine that fails", func(t *testing.T) {
			l := ll.openLog(t)
			appendCommitted(t, l, payloads(1, 3)...)
			r := newRecorder(t, l, 0)
			r.failAt = 2
			if err := l.Run(t.Context(), r); !errors.Is(err, errApply) {
				t.Fatalf("Run returned %v, want the error of the state machine", err)
			}
			r.checkEvents(t, appliedFrom(1, payloads(1, 1)))
			// The state machine did not apply the entry at LSN 2, so the
			// next Run passes it again.
			ru := start(t, l, r)
			r.wait(t, ru, 3)
			ru.stopCanceled(t)
			r.checkEvents(t, appliedFrom(1, payloads(1, 3)))
		})

		t.Run("Run with a state machine ahead of the log", func(t *testing.T) {
			l := ll.openLog(t)
			appendCommitted(t, l, payload(1))
			err := l.Run(t.Context(), newRecorder(t, l, 2))
			if err == nil || errors.Is(err, loglayer.ErrClosed) {
				t.Errorf("Run returned %v, want an error that is not ErrClosed", err)
			}
		})

		t.Run("after Close", func(t *testing.T) {
			l := ll.openLog(t)
			appendCommitted(t, l, payload(1))
			r := newRecorder(t, l, 0)
			ru := start(t, l, r)
			r.wait(t, ru, 1)
			if err := l.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if err := ru.returned(t); !errors.Is(err, loglayer.ErrClosed) {
				t.Errorf("the Run at Close returned %v, want ErrClosed", err)
			}
			if lsn, err := l.Append(t.Context(), payload(2)); !errors.Is(err, loglayer.ErrClosed) {
				t.Errorf("Append = %d, %v, want ErrClosed", lsn, err)
			}
			if err := l.WaitCommitted(t.Context(), 1); !errors.Is(err, loglayer.ErrClosed) {
				t.Errorf("WaitCommitted = %v, want ErrClosed", err)
			}
			if err := l.Run(t.Context(), newRecorder(t, l, 0)); !errors.Is(err, loglayer.ErrClosed) {
				t.Errorf("Run = %v, want ErrClosed", err)
			}
			if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 1}); !errors.Is(err, loglayer.ErrClosed) {
				t.Errorf("SaveSnapshot = %v, want ErrClosed", err)
			}
			if err := l.Close(); !errors.Is(err, loglayer.ErrClosed) {
				t.Errorf("the second Close = %v, want ErrClosed", err)
			}
		})
	})
}
