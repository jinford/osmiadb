package adjudicator

import (
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// state is the state of the counters that the tests read: the value of each
// counter, at an LSN. It records the LSN from which each read asked.
type state struct {
	values map[string]uint64
	lsn    logentry.LSN
	// from holds the LSN from which each read asked, in order.
	from []logentry.LSN
	// err is the error of each read, when it is not nil.
	err error
}

// read returns the read of the counter at key in s.
func (s *state) read(key string) commitrequest.ReadCounter {
	return func(from logentry.LSN) (uint64, logentry.LSN, error) {
		s.from = append(s.from, from)
		if s.err != nil {
			return 0, 0, s.err
		}
		return s.values[key], max(s.lsn, from), nil
	}
}

// counterMark returns the mark of the counter at key.
func counterMark(key string) Mark {
	return Mark{Key: []byte(key), Prefix: []byte{8}, Value: commitrequest.Counter}
}

// take takes a number from the counter at key with the highest number
// limit, and fails the test on an error.
func take(t *testing.T, a *Adjudicator, s *state, key string, limit uint64) uint64 {
	t.Helper()
	n, err := a.TakeNumber([]byte(key), limit, s.read(key))
	if err != nil {
		t.Fatalf("TakeNumber of %s: %v", key, err)
	}
	return n
}

// written returns the value that the entry at lsn wrote at key, and false
// when it wrote none.
func written(t *testing.T, j *journal, lsn logentry.LSN, key string) (uint64, bool) {
	t.Helper()
	for _, m := range j.entry(t, lsn).Mutations {
		if put, ok := m.(logentry.TablePut); ok && string(put.Key) == key {
			if len(put.Value) == 0 || put.Value[0] != 8 {
				t.Fatalf("the entry at LSN %d wrote %x at %s, want the prefix of the mark", lsn, put.Value, key)
			}
			n, size := binary.Uvarint(put.Value[1:])
			if size <= 0 || 1+size != len(put.Value) {
				t.Fatalf("the entry at LSN %d wrote %x at %s, want the prefix and a varint", lsn, put.Value, key)
			}
			return n, true
		}
	}
	return 0, false
}

// A counter gives the numbers after the value that it read, each once, in
// increasing order, and reads the state once. A value that a writer writes
// itself raises the counter when it is higher. After the highest number of
// the counter, TakeNumber gives 0.
func TestACounterGivesEachNumberOnceInIncreasingOrder(t *testing.T) {
	a := Start(Config{Journal: newJournal(0), Clock: fixedClock{}})
	s := &state{values: map[string]uint64{"c": 5}}
	for want := uint64(6); want <= 8; want++ {
		if n := take(t, a, s, "c", 100); n != want {
			t.Fatalf("TakeNumber gave %d, want %d", n, want)
		}
	}
	if err := a.RaiseCounter([]byte("c"), 100, 20, s.read("c")); err != nil {
		t.Fatal(err)
	}
	if err := a.RaiseCounter([]byte("c"), 100, 10, s.read("c")); err != nil {
		t.Fatal(err)
	}
	if n := take(t, a, s, "c", 100); n != 21 {
		t.Fatalf("TakeNumber after the raises to 20 and 10 gave %d, want 21", n)
	}
	if len(s.from) != 1 {
		t.Fatalf("the counter read the state %d times, want once", len(s.from))
	}
	if err := a.RaiseCounter([]byte("c"), 100, 99, s.read("c")); err != nil {
		t.Fatal(err)
	}
	if n := take(t, a, s, "c", 100); n != 100 {
		t.Fatalf("TakeNumber gave %d, want the highest number 100", n)
	}
	if n := take(t, a, s, "c", 100); n != 0 {
		t.Fatalf("TakeNumber after the highest number gave %d, want 0", n)
	}
	s.err = errors.New("the state stopped")
	if _, err := a.TakeNumber([]byte("d"), 100, s.read("d")); !errors.Is(err, s.err) {
		t.Fatalf("TakeNumber of a counter whose read fails = %v, want the error of the read", err)
	}
}

// The mark of a counter writes the highest number that the counter gave
// when the Adjudicator appended the entry, also a number that another
// transaction took after the transaction of the mark. A mark of a counter
// whose key an entry deleted after the number writes nothing.
func TestTheMarkOfACounterHoldsItsHighestNumberAtTheAppend(t *testing.T) {
	j := newJournal(0)
	a := Start(Config{Journal: j, Clock: fixedClock{}})
	s := &state{values: map[string]uint64{}}
	take(t, a, s, "c", 100)
	take(t, a, s, "c", 100)
	ans := commit(t, a, Request{Mutations: puts("row"), Marks: []Mark{counterMark("c")}})
	if n, ok := written(t, j, ans.LSN, "c"); !ok || n != 2 {
		t.Fatalf("the mark wrote %d (%v), want 2", n, ok)
	}
	if err := a.RaiseCounter([]byte("c"), 100, 50, s.read("c")); err != nil {
		t.Fatal(err)
	}
	ans = commit(t, a, Request{Mutations: puts("row 2"), Marks: []Mark{counterMark("c")}})
	if n, _ := written(t, j, ans.LSN, "c"); n != 50 {
		t.Fatalf("the mark after the raise wrote %d, want 50", n)
	}
	commit(t, a, Request{Mutations: []logentry.Mutation{logentry.TableDeleteRange{Lower: []byte("a"), Upper: []byte("d")}}})
	ans = commit(t, a, Request{Mutations: puts("row 3"), Marks: []Mark{counterMark("c")}})
	if n, ok := written(t, j, ans.LSN, "c"); ok {
		t.Fatalf("the mark of a deleted counter wrote %d, want nothing", n)
	}
}

// After an entry that deletes the key of a counter, by a range or alone, the
// Adjudicator reads the counter again, from a state at that entry or after
// it. A read of an older state is read again.
func TestAnEntryThatDeletesACounterMakesTheAdjudicatorReadItAgain(t *testing.T) {
	j := newJournal(0)
	a := Start(Config{Journal: j, Clock: fixedClock{}, Floor: 0})
	s := &state{values: map[string]uint64{"c": 3, "d": 7}}
	take(t, a, s, "c", 100)
	take(t, a, s, "d", 100)
	ranged := commit(t, a, Request{Mutations: []logentry.Mutation{logentry.TableDeleteRange{Lower: []byte("b"), Upper: []byte("cc")}}})
	s.values["c"] = 0
	if n := take(t, a, s, "c", 100); n != 1 {
		t.Fatalf("TakeNumber after the delete of the counter gave %d, want 1", n)
	}
	if got := s.from[len(s.from)-1]; got != ranged.LSN {
		t.Fatalf("the read after the delete asked from LSN %d, want %d", got, ranged.LSN)
	}
	if n := take(t, a, s, "d", 100); n != 9 {
		t.Fatalf("the counter outside the deleted range gave %d, want 9", n)
	}
	alone := commit(t, a, Request{Mutations: []logentry.Mutation{logentry.TableDelete{Key: []byte("d")}}})
	s.values["d"] = 0
	reads := len(s.from)
	stale := true
	read := func(from logentry.LSN) (uint64, logentry.LSN, error) {
		s.from = append(s.from, from)
		if stale {
			stale = false
			return 9, alone.LSN - 1, nil
		}
		return 0, alone.LSN, nil
	}
	if n, err := a.TakeNumber([]byte("d"), 100, read); err != nil || n != 1 {
		t.Fatalf("TakeNumber after the delete of the key alone = %d, %v, want 1", n, err)
	}
	if got := s.from[reads:]; !slices.Equal(got, []logentry.LSN{alone.LSN, alone.LSN}) {
		t.Fatalf("the reads after the delete asked from %v, want twice from %d: the read of an older state is read again", got, alone.LSN)
	}
}

// Above its limit of counters, the Adjudicator lets go of each counter whose
// value an entry wrote, and reads such a counter again from a state at that
// entry or after it. It keeps a counter that gave a number that no entry
// wrote.
func TestTheAdjudicatorLetsGoOfTheCountersThatAnEntryWrote(t *testing.T) {
	j := newJournal(0)
	a := Start(Config{Journal: j, Clock: fixedClock{}})
	a.counters.max = 2
	s := &state{values: map[string]uint64{}}
	take(t, a, s, "a", 100)
	wrote := commit(t, a, Request{Mutations: puts("row"), Marks: []Mark{counterMark("a")}})
	take(t, a, s, "b", 100)
	take(t, a, s, "c", 100)
	if _, ok := a.counters.held["a"]; ok {
		t.Fatal("the Adjudicator holds the written counter a past its limit")
	}
	if _, ok := a.counters.held["b"]; !ok {
		t.Fatal("the Adjudicator let go of the counter b, whose number no entry wrote")
	}
	s.values["a"] = 1
	reads := len(s.from)
	if n := take(t, a, s, "a", 100); n != 2 {
		t.Fatalf("the counter a gave %d after the Adjudicator read it again, want 2", n)
	}
	if got := s.from[reads]; got != wrote.LSN {
		t.Fatalf("the read of a asked from LSN %d, want %d, the entry that wrote it", got, wrote.LSN)
	}
}

// SaveNumbers appends an entry that writes the counter past the number, and
// waits until the Journal committed it. A later number up to that value
// needs no entry. It fails with LEADER_UNAVAILABLE when the Journal does not
// confirm the entry, and with the error of the context when the context
// ends first.
func TestSaveNumbersWritesTheNumbersBeforeTheCallerShowsThem(t *testing.T) {
	j := newJournal(0)
	a := Start(Config{Journal: j, Clock: fixedClock{}})
	s := &state{values: map[string]uint64{}}
	n := take(t, a, s, "c", 100)
	if err := a.SaveNumbers(t.Context(), []commitrequest.Save{{Mark: counterMark("c"), Number: n}}); err != nil {
		t.Fatalf("SaveNumbers: %v", err)
	}
	if j.count() != 1 {
		t.Fatalf("the journal took %d entries, want the entry of the save", j.count())
	}
	if v, _ := written(t, j, 1, "c"); v != n+saveAhead {
		t.Fatalf("the save wrote %d, want %d", v, n+saveAhead)
	}
	n = take(t, a, s, "c", 100)
	if err := a.SaveNumbers(t.Context(), []commitrequest.Save{{Mark: counterMark("c"), Number: n}}); err != nil {
		t.Fatalf("SaveNumbers of a written number: %v", err)
	}
	if j.count() != 1 {
		t.Fatalf("the journal took %d entries, want no entry for a number that an entry wrote", j.count())
	}

	if err := a.RaiseCounter([]byte("c"), 100, 90, s.read("c")); err != nil {
		t.Fatal(err)
	}
	n = take(t, a, s, "c", 100)
	if err := a.SaveNumbers(t.Context(), []commitrequest.Save{{Mark: counterMark("c"), Number: n}}); err != nil {
		t.Fatalf("SaveNumbers near the highest number: %v", err)
	}
	if v, _ := written(t, j, 2, "c"); v != 100 {
		t.Fatalf("the save near the highest number wrote %d, want the highest number 100", v)
	}

	j.waitErr = errors.New("the replicas did not answer")
	n = take(t, a, s, "d", 100)
	err := a.SaveNumbers(t.Context(), []commitrequest.Save{{Mark: counterMark("d"), Number: n}})
	wantReason(t, "SaveNumbers that the journal does not confirm", err, reasons.LeaderUnavailable)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	n = take(t, a, s, "d", 100)
	if err := a.SaveNumbers(ctx, []commitrequest.Save{{Mark: counterMark("d"), Number: n}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("SaveNumbers whose context ended = %v, want the end of the context", err)
	}
}
