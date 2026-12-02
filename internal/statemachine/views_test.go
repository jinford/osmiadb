package statemachine_test

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/testworkers"
	"github.com/osmiadb/osmia/internal/vfs"
)

// view returns a View of the state of m, and fails the test on an error.
func view(t *testing.T, m *statemachine.Machine) *statemachine.View {
	t.Helper()
	v, err := m.Views().View()
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	return v
}

// closeView closes v, and fails the test on an error.
func closeView(t *testing.T, v *statemachine.View) {
	t.Helper()
	if err := v.Close(); err != nil {
		t.Errorf("Close of the View: %v", err)
	}
}

// isClosed reports whether ch is closed, without waiting. The code of the
// State Machine has no select, so isClosed tries one receive through
// reflect. Nothing sends on ch, so a receive that does not wait finds ch
// closed.
func isClosed(ch <-chan struct{}) bool {
	received, _ := reflect.ValueOf(ch).TryRecv()
	return received.IsValid()
}

// modelAt returns the model of the first n entries of the history.
func modelAt(n int) *model {
	md := newModel()
	for _, e := range history[:n] {
		md.apply(e)
	}
	return md
}

// checkView fails the test when v does not read the tables of md at lsn.
func checkView(t *testing.T, v *statemachine.View, md *model, lsn logentry.LSN) {
	t.Helper()
	if v.LSN() != lsn {
		t.Errorf("the View is at LSN %d, want LSN %d", v.LSN(), lsn)
	}
	got := map[string]string{}
	if err := v.Scan(nil, nil, func(key, value []byte) error {
		got[string(key)] = string(value)
		return nil
	}); err != nil {
		t.Fatalf("Scan of the View: %v", err)
	}
	if !maps.Equal(got, md.tables) {
		t.Errorf("the View at LSN %d reads %q, want %q", v.LSN(), got, md.tables)
	}
	// The keys that any entry of the history writes, and one that none
	// writes.
	keys := []string{"never"}
	for _, e := range history {
		for _, eff := range e.mutations {
			if p, ok := eff.(logentry.TablePut); ok {
				keys = append(keys, string(p.Key))
			}
		}
	}
	for _, k := range keys {
		value, found, err := v.Get([]byte(k))
		want, ok := md.tables[k]
		if err != nil || found != ok || string(value) != want {
			t.Errorf("Get(%q) of the View at LSN %d = %q, %t, %v, want %q, %t", k, v.LSN(), value, found, err, want, ok)
		}
	}
}

// TestAViewReadsTheStateAtItsLSNWhileTheMachineAppliesLaterEntries takes a
// View after each entry of the history, and then applies the later entries
// and makes a checkpoint, which moves the data to the files of the disk. The
// later entries replace values, delete keys, and delete ranges. The View
// still reads the state at its LSN, and a new View reads the last state.
func TestAViewReadsTheStateAtItsLSNWhileTheMachineAppliesLaterEntries(t *testing.T) {
	for k := range len(history) + 1 {
		t.Run(fmt.Sprintf("a view at LSN %d", k), func(t *testing.T) {
			m := build(t, history[:k]...)
			v := view(t, m)
			defer closeView(t, v)
			applyAll(t, m, history[k:]...)
			if err := m.Checkpoint(); err != nil {
				t.Fatalf("Checkpoint: %v", err)
			}
			checkView(t, v, modelAt(k), logentry.LSN(k))

			last := view(t, m)
			defer closeView(t, last)
			checkView(t, last, modelAt(len(history)), logentry.LSN(len(history)))
		})
	}
}

// TestWaitClosesWhenTheMachineAppliesTheEntry waits for LSNs before the
// Machine applies their entries. Each channel closes when the Machine
// applied its entry, and not before.
func TestWaitClosesWhenTheMachineAppliesTheEntry(t *testing.T) {
	m := newMachine(t)
	views := m.Views()
	if !isClosed(views.Wait(0)) {
		t.Error("Wait(0) of a new Machine is open, want it closed: the empty state is the state at LSN 0")
	}
	first, second := views.Wait(1), views.Wait(2)
	if isClosed(first) || isClosed(second) {
		t.Fatal("a channel of Wait is closed before the Machine applied its entry")
	}
	applyAll(t, m, history[0])
	if !isClosed(first) || isClosed(second) {
		t.Fatalf("after LSN 1, the channels of Wait(1) and Wait(2) are closed: %t and %t, want true and false", isClosed(first), isClosed(second))
	}
	if lsn, err := views.Applied(); lsn != 1 || err != nil {
		t.Errorf("Applied = %d, %v after LSN 1, want 1 and no error", lsn, err)
	}
	applyAll(t, m, history[1])
	if !isClosed(second) || !isClosed(views.Wait(2)) {
		t.Error("after LSN 2, a channel of Wait(2) is open, want it closed")
	}
	v := view(t, m)
	defer closeView(t, v)
	checkView(t, v, modelAt(2), 2)
}

// TestViewsFailAfterTheMachineCloses closes a Machine while a View is open
// and a channel of Wait waits. The channel closes, the Views and the View
// fail, and the Close of the Machine succeeds.
func TestViewsFailAfterTheMachineCloses(t *testing.T) {
	m, err := statemachine.Open(vfs.NewMem(), "state", statemachine.Options{Clock: clock.Real{}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	applyAll(t, m, history[0])
	views := m.Views()
	v := view(t, m)
	waits := views.Wait(5)
	if err := m.Close(); err != nil {
		t.Fatalf("Close of the Machine with an open View: %v", err)
	}
	if !isClosed(waits) {
		t.Error("the channel of Wait is open after Close, want it closed")
	}
	if _, err := views.View(); !errors.Is(err, statemachine.ErrClosed) {
		t.Errorf("View after Close returned %v, want an error with %v", err, statemachine.ErrClosed)
	}
	if _, err := views.Applied(); !errors.Is(err, statemachine.ErrClosed) {
		t.Errorf("Applied after Close returned %v, want an error with %v", err, statemachine.ErrClosed)
	}
	if !isClosed(views.Wait(6)) {
		t.Error("Wait after Close returned an open channel, want a closed one")
	}
	calls := []struct {
		name string
		err  error
	}{
		{"Get", func() error { _, _, err := v.Get([]byte("a")); return err }()},
		{"Scan", v.Scan(nil, nil, func([]byte, []byte) error { return nil })},
		{"Close", v.Close()},
	}
	for _, c := range calls {
		if !errors.Is(c.err, kv.ErrClosed) {
			t.Errorf("%s of a View after Close of the Machine returned %v, want an error with %v", c.name, c.err, kv.ErrClosed)
		}
	}
}

// TestViewsWaitForTheEntriesThatTheTableLayerHeld starts a Machine at LSN 2
// on a Table / State layer that holds the writes of every entry of the
// history. Until the Machine applied those entries again, the layer does not
// hold the state at one LSN: View fails, and Wait does not close, also for
// LSN 2. After the last entry, the Views give the last state.
func TestViewsWaitForTheEntriesThatTheTableLayerHeld(t *testing.T) {
	const start = 2
	fsys := vfs.NewMem()
	m := openLayers(t, fsys, smallSegments).start(t, statemachine.Start{})
	applyAll(t, m, history...)
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	lengths := map[uint64]uint64{}
	for _, e := range history[:start] {
		lengths = streamLengths(e, lengths)
	}
	l := openLayers(t, fsys, smallSegments)
	for _, id := range l.streams.Streams() {
		if err := l.streams.Truncate(id, lengths[id]); err != nil {
			t.Fatalf("Truncate stream %d: %v", id, err)
		}
	}
	m = l.start(t, statemachine.Start{LSN: start, LeaderTime: history[start-1].at})
	views := m.Views()
	waits := views.Wait(start)
	for i := start; i < len(history); i++ {
		if v, err := views.View(); err == nil {
			closeView(t, v)
			t.Fatalf("View at LSN %d returned a View at LSN %d, want an error", m.AppliedLSN(), v.LSN())
		}
		if isClosed(waits) {
			t.Fatalf("at LSN %d, the channel of Wait(%d) is closed, want it open", m.AppliedLSN(), start)
		}
		if lsn, err := views.Applied(); lsn != 0 || err != nil {
			t.Fatalf("Applied = %d, %v at LSN %d, want 0 and no error", lsn, err, m.AppliedLSN())
		}
		applyAll(t, m, history[i])
	}
	if !isClosed(waits) {
		t.Fatalf("after the last entry, the channel of Wait(%d) is open, want it closed", start)
	}
	v := view(t, m)
	defer closeView(t, v)
	checkView(t, v, modelAt(len(history)), logentry.LSN(len(history)))
}

// TestViewsGiveTheStateOfARestoredSnapshot restores a snapshot at LSN 5 into
// a Machine at LSN 1. The channel of Wait for an LSN in between closes, and
// a View reads the state of the snapshot.
func TestViewsGiveTheStateOfARestoredSnapshot(t *testing.T) {
	s := snapshot(t, build(t, history[:5]...))
	m := build(t, history[:1]...)
	waits := m.Views().Wait(3)
	restore(t, m, s)
	if !isClosed(waits) {
		t.Error("after the restore of the snapshot at LSN 5, the channel of Wait(3) is open, want it closed")
	}
	v := view(t, m)
	defer closeView(t, v)
	checkView(t, v, modelAt(5), 5)
}

// TestViewsGiveWholeEntriesWhileTheMachineApplies applies entries on one
// goroutine while other goroutines take Views. Each entry deletes the range
// of the keys of the test, and writes its LSN to each key. So each View reads
// one entry whole: every key holds the LSN of the View. A channel of Wait
// that closed before a View was taken promises a View at its LSN or after.
func TestViewsGiveWholeEntriesWhileTheMachineApplies(t *testing.T) {
	const entries, readers, viewsPerReader, keys = 100, 4, 200, 3
	var data [][]byte
	for n := 1; n <= entries; n++ {
		mutations := []logentry.Mutation{delRange("k", "l")}
		for k := range keys {
			mutations = append(mutations, put(fmt.Sprintf("k%d", k), strconv.Itoa(n)))
		}
		data = append(data, mustEncode(t, logentry.Entry{LeaderTime: t0, Mutations: mutations}))
	}
	m := newMachine(t)
	err := testworkers.Start(1+readers, func(i int) error {
		if i == 0 {
			for n, d := range data {
				if err := m.Apply(logentry.LSN(n+1), d); err != nil {
					return err
				}
			}
			return nil
		}
		for j := range viewsPerReader {
			lsn := logentry.LSN(1 + (i*viewsPerReader+j)%entries)
			done, err := checkWholeEntry(m.Views(), lsn, entries, keys)
			if err != nil || done {
				return err
			}
		}
		return nil
	}).Wait()
	if err != nil {
		t.Fatal(err)
	}
}

// checkWholeEntry checks one View of views, and reports whether it is at the
// LSN last. It fails when the View does not read one entry whole, or when the
// channel of Wait(lsn) closed before the View, and the View is before lsn.
func checkWholeEntry(views *statemachine.Views, lsn, last logentry.LSN, keys int) (done bool, err error) {
	waited := isClosed(views.Wait(lsn))
	v, err := views.View()
	if err != nil {
		return false, fmt.Errorf("View: %w", err)
	}
	defer func() {
		if cerr := v.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("Close of the View: %w", cerr))
		}
	}()
	if waited && v.LSN() < lsn {
		return false, fmt.Errorf("after the channel of Wait(%d) closed, View returned a View at LSN %d", lsn, v.LSN())
	}
	var got []string
	if err := v.Scan(nil, nil, func(key, value []byte) error {
		got = append(got, string(key)+"="+string(value))
		return nil
	}); err != nil {
		return false, fmt.Errorf("Scan of the View at LSN %d: %w", v.LSN(), err)
	}
	var want []string
	if v.LSN() > 0 {
		for k := range keys {
			want = append(want, fmt.Sprintf("k%d=%d", k, v.LSN()))
		}
	}
	if !slices.Equal(got, want) {
		return false, fmt.Errorf("the View at LSN %d reads %q, want %q", v.LSN(), got, want)
	}
	return v.LSN() == last, nil
}

// TestViewsGiveTheLeaderTimeOfThePublishedEntry checks that the leader time
// of the Views follows the LSN that it publishes: after an entry, after a
// restore, and at a start whose layers hold the writes of later entries.
func TestViewsGiveTheLeaderTimeOfThePublishedEntry(t *testing.T) {
	m := newMachine(t)
	if at := m.Views().LeaderTime(); !at.IsZero() {
		t.Errorf("LeaderTime of the empty state = %v, want the zero time", at)
	}
	applyAll(t, m, history[:4]...)
	if at := m.Views().LeaderTime(); !at.Equal(history[3].at) {
		t.Errorf("LeaderTime after LSN 4 = %v, want %v", at, history[3].at)
	}
	restore(t, m, snapshot(t, build(t, history[:7]...)))
	if at := m.Views().LeaderTime(); !at.Equal(history[6].at) {
		t.Errorf("LeaderTime after the restore of LSN 7 = %v, want %v", at, history[6].at)
	}

	const start = 2
	fsys := vfs.NewMem()
	held := openLayers(t, fsys, smallSegments).start(t, statemachine.Start{})
	applyAll(t, held, history[:3]...)
	if err := held.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	lengths := map[uint64]uint64{}
	for _, e := range history[:start] {
		lengths = streamLengths(e, lengths)
	}
	l := openLayers(t, fsys, smallSegments)
	for _, id := range l.streams.Streams() {
		if err := l.streams.Truncate(id, lengths[id]); err != nil {
			t.Fatalf("Truncate stream %d: %v", id, err)
		}
	}
	held = l.start(t, statemachine.Start{LSN: start, LeaderTime: history[start-1].at})
	if at := held.Views().LeaderTime(); !at.IsZero() {
		t.Errorf("LeaderTime while the Machine applies again the entries that the layer held = %v, want the zero time", at)
	}
	applyAll(t, held, history[start])
	if at := held.Views().LeaderTime(); !at.Equal(history[start].at) {
		t.Errorf("LeaderTime after the entries that the layer held = %v, want %v", at, history[start].at)
	}
}
