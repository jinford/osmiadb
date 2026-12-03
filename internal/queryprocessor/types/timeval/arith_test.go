package timeval

import (
	"math"
	"math/big"
	"testing"
)

// The arithmetic is exact inside the ranges, and reports a result outside a
// range, also at the ends of the ranges and for operands that overflow 64
// bits.

func TestTheArithmeticOfInstantsAndLengthsStaysInTheRanges(t *testing.T) {
	first, _ := TimestampFromMicros(minMicros)
	last, _ := TimestampFromMicros(maxMicros)
	longest, _ := IntervalFromMicros(MaxIntervalMicros)
	oneUs, _ := IntervalFromMicros(1)
	if _, ok := last.Add(oneUs); ok {
		t.Errorf("the last instant + 1 µs is in the range")
	}
	if _, ok := first.Add(oneUs.Neg()); ok {
		t.Errorf("the first instant - 1 µs is in the range")
	}
	if u, ok := first.Add(last.Sub(first)); !ok || u != last {
		t.Errorf("the first instant + (the last - the first) = %d, %t, want the last instant", u.Micros(), ok)
	}
	if _, ok := first.Add(longest); ok {
		t.Errorf("the first instant + the longest interval is in the range")
	}
	if d := last.Sub(first); d.Micros() != maxMicros-minMicros || d.Micros() > MaxIntervalMicros {
		t.Errorf("the last instant - the first = %d, want %d inside the range of INTERVAL", d.Micros(), maxMicros-minMicros)
	}
	if d := first.Sub(last); d.Micros() != minMicros-maxMicros {
		t.Errorf("the first instant - the last = %d, want %d", d.Micros(), minMicros-maxMicros)
	}
	if _, ok := longest.Add(oneUs); ok {
		t.Errorf("the longest interval + 1 µs is in the range")
	}
	if s, ok := longest.Add(longest.Neg()); !ok || s.Micros() != 0 {
		t.Errorf("the longest interval - itself = %d, %t", s.Micros(), ok)
	}
	if _, ok := longest.Neg().Add(oneUs.Neg()); ok {
		t.Errorf("-(the longest interval) - 1 µs is in the range")
	}
}

func TestIntervalMulAndDiv(t *testing.T) {
	limit := big.NewInt(MaxIntervalMicros)
	ns := []int64{0, 1, -1, 2, -2, 7, 1000, 86_400_000_000, MaxIntervalMicros, -MaxIntervalMicros, MaxIntervalMicros + 1, 1 << 32, math.MaxInt64, math.MinInt64, math.MinInt64 + 1}
	for _, m := range []int64{0, 1, -1, 3, day, -day, 1 << 32, MaxIntervalMicros, -MaxIntervalMicros, MaxIntervalMicros / 7} {
		i, _ := IntervalFromMicros(m)
		for _, n := range ns {
			want := new(big.Int).Mul(big.NewInt(m), big.NewInt(n))
			wantOK := new(big.Int).Abs(want).Cmp(limit) <= 0
			p, ok := i.Mul(n)
			if ok != wantOK || ok && p.Micros() != want.Int64() {
				t.Errorf("%d µs * %d = %d, %t, want %s, %t", m, n, p.Micros(), ok, want, wantOK)
			}
			if n == 0 {
				continue
			}
			if got, want := i.Div(n).Micros(), new(big.Int).Quo(big.NewInt(m), big.NewInt(n)).Int64(); got != want {
				t.Errorf("%d µs / %d = %d, want %d", m, n, got, want)
			}
		}
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Errorf("an INTERVAL divided by 0 did not panic")
			}
		}()
		Interval{micros: 1}.Div(0)
	}()
}

func TestDateDaysAndIntervalDays(t *testing.T) {
	first, _ := DateFromDays(minDays)
	last, _ := DateFromDays(maxDays)
	for _, tt := range []struct {
		d    Date
		days int64
		ok   bool
	}{
		{first, 0, true},
		{first, -1, false},
		{first, maxDays - minDays, true},
		{first, maxDays - minDays + 1, false},
		{last, minDays - maxDays, true},
		{last, 1, false},
		{last, math.MinInt64, false},
		{first, math.MaxInt64, false},
	} {
		e, ok := tt.d.AddDays(tt.days)
		if ok != tt.ok || ok && int64(e.Days()) != int64(tt.d.Days())+tt.days {
			t.Errorf("%d + %d days = %d, %t, want ok %t", tt.d.Days(), tt.days, e.Days(), ok, tt.ok)
		}
	}
	if got := last.Sub(first); got != maxDays-minDays {
		t.Errorf("the last date - the first = %d, want %d", got, maxDays-minDays)
	}
	for _, tt := range []struct {
		micros int64
		days   int64
		whole  bool
	}{
		{0, 0, true},
		{day, 1, true},
		{-3 * day, -3, true},
		{day + 1, 1, false},
		{-day - 1, -1, false},
		{day - 1, 0, false},
		{hour, 0, false},
	} {
		i, _ := IntervalFromMicros(tt.micros)
		if days, whole := i.Days(); days != tt.days || whole != tt.whole {
			t.Errorf("Days of %d µs = %d, %t, want %d, %t", tt.micros, days, whole, tt.days, tt.whole)
		}
	}
}
