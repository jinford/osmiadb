package adjudicator_test

import (
	"bytes"
	"encoding/binary"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/osmiadb/osmia/internal/adjudicator"
	"github.com/osmiadb/osmia/internal/testkit/testworkers"
)

// millisOf returns the milliseconds since 1970 that the UUID u of version 7
// holds.
func millisOf(u uuid.UUID) int64 {
	return int64(binary.BigEndian.Uint64(u[:8]) >> 16)
}

// checkV7 fails the test when u is not a UUID of version 7 with the variant
// of RFC 9562.
func checkV7(t *testing.T, u uuid.UUID) {
	t.Helper()
	if u[6]>>4 != 7 || u[8]>>6 != 0b10 {
		t.Fatalf("NewV7 returned %s, which has the version %d and the variant %b, want 7 and 10", u, u[6]>>4, u[8]>>6)
	}
}

// The UUIDs of version 7 that many callers take at once grow in the order
// of the calls, while the clock under the LeaderClock moves back and forth.
func TestUUIDv7GrowsInTheOrderOfTheCallsWhileTheClockGoesBack(t *testing.T) {
	const callers, each = 8, 200
	base := &jumpClock{}
	l := adjudicator.NewLeaderClock(base, time.Time{})
	var (
		mu  sync.Mutex
		ids []uuid.UUID
	)
	calls := testworkers.Start(callers, func(int) error {
		for range each {
			// The lock makes the order of the slice the order of the
			// calls.
			mu.Lock()
			ids = append(ids, l.NewV7())
			mu.Unlock()
		}
		return nil
	})
	if err := calls.Wait(); err != nil {
		t.Fatal(err)
	}
	for i, u := range ids {
		checkV7(t, u)
		if i > 0 && bytes.Compare(u[:], ids[i-1][:]) <= 0 {
			t.Fatalf("call %d of NewV7 returned %s, which is not greater than %s of call %d", i, u, ids[i-1], i-1)
		}
	}
	if !base.wentBack() {
		t.Fatalf("the clock under the LeaderClock never went back, so the test checked nothing")
	}
}

// A UUID holds the millisecond of the leader time. While the clock stays
// behind the leader time, the UUIDs keep its millisecond, and still grow.
func TestUUIDv7HoldsTheMillisecondOfTheLeaderTime(t *testing.T) {
	base := &setClock{now: t0.Add(1500 * time.Microsecond)}
	l := adjudicator.NewLeaderClock(base, time.Time{})
	first := l.NewV7()
	if got, want := millisOf(first), t0.Add(time.Millisecond).UnixMilli(); got != want {
		t.Fatalf("the leader time is %s, and the UUID holds the millisecond %d, want %d", l.Now(), got, want)
	}
	base.set(t0.Add(-time.Hour))
	second := l.NewV7()
	if millisOf(second) != millisOf(first) || bytes.Compare(second[:], first[:]) <= 0 {
		t.Fatalf("with the clock an hour back, NewV7 returned %s after %s, want the same millisecond and a greater UUID", second, first)
	}
	if got := l.Now(); !got.Equal(t0.Add(1500 * time.Microsecond)) {
		t.Fatalf("the UUIDs moved the leader time to %s, want it to stay at %s", got, t0.Add(1500*time.Microsecond))
	}
}

// A LeaderClock of a new term starts at the floor, the leader time of the
// last entry. Its first UUID takes the millisecond after the floor, also
// when the clock under it went back, so it is greater than each UUID that
// the term before took up to the floor. The leader time then moves to the
// start of that millisecond, so a later floor is not before it.
func TestUUIDv7OfANewTermIsGreaterThanTheUUIDsBeforeItsFloor(t *testing.T) {
	base := &setClock{now: t0.Add(1500 * time.Microsecond)}
	old := adjudicator.NewLeaderClock(base, time.Time{})
	var last uuid.UUID
	for range 100 {
		last = old.NewV7()
	}
	floor := old.Now()

	base.set(t0.Add(-24 * time.Hour))
	next := adjudicator.NewLeaderClock(base, floor)
	first := next.NewV7()
	if bytes.Compare(first[:], last[:]) <= 0 {
		t.Fatalf("the first UUID %s of the new term is not greater than the last UUID %s before its floor %s", first, last, floor)
	}
	start := t0.Add(2 * time.Millisecond)
	if got := millisOf(first); got != start.UnixMilli() {
		t.Fatalf("the first UUID of the new term holds the millisecond %d, want %d, the one after the floor %s", got, start.UnixMilli(), floor)
	}
	if got := next.Now(); !got.Equal(start) {
		t.Fatalf("after the first UUID of the new term, the leader time is %s, want %s, the start of its millisecond", got, start)
	}

	// A third term, whose floor is the leader time of an entry after the
	// first UUID, starts after that UUID too.
	third := adjudicator.NewLeaderClock(base, next.Now())
	if u := third.NewV7(); bytes.Compare(u[:], first[:]) <= 0 {
		t.Fatalf("the first UUID %s of the third term is not greater than %s of the second term", u, first)
	}
}
