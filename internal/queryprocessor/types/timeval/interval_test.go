package timeval

import (
	"math"
	"math/rand/v2"
	"testing"
)

const (
	us     = int64(1)
	ms     = 1000 * us
	second = 1000 * ms
	minute = 60 * second
	hour   = 60 * minute
	day    = 24 * hour
)

func TestFormatInterval(t *testing.T) {
	tests := []struct {
		micros int64
		want   string
	}{
		{0, "0 seconds"},
		{day + 2*hour + 30*second, "1 day 2 hours 30 seconds"},
		{1500 * ms, "1.5 seconds"},
		{-90 * minute, "-1 hour -30 minutes"},
		{30 * minute, "30 minutes"},
		{-day, "-1 day"},
		{second, "1 second"},
		{2 * second, "2 seconds"},
		{us, "0.000001 seconds"},
		{-us, "-0.000001 seconds"},
		{500 * ms, "0.5 seconds"},
		{second + us, "1.000001 seconds"},
		{2*day + hour + minute + second, "2 days 1 hour 1 minute 1 second"},
		{day + 120*ms, "1 day 0.12 seconds"},
		{MaxIntervalMicros, "3652500 days"},
		{-MaxIntervalMicros, "-3652500 days"},
		{MaxIntervalMicros - us, "3652499 days 23 hours 59 minutes 59.999999 seconds"},
	}
	for _, tt := range tests {
		if got := mustInterval(t, tt.micros).Format(); got != tt.want {
			t.Errorf("Format(%d) = %q, want %q", tt.micros, got, tt.want)
		}
	}
}

func TestParseInterval(t *testing.T) {
	tests := []struct {
		text string
		want int64
		// reason is the reason of the error, or "".
		reason string
	}{
		{"30 minutes", 30 * minute, ""},
		{"-1 day", -day, ""},
		{"1 day 2 hours 30 seconds", day + 2*hour + 30*second, ""},
		{"1.5 seconds", 1500 * ms, ""},
		{"-1 hour -30 minutes", -90 * minute, ""},
		{"0 seconds", 0, ""},
		{"1 days", day, ""},
		{"2 day", 2 * day, ""},
		{"1 hour", hour, ""},
		{"1 minute", minute, ""},
		{"1 second", second, ""},
		{"1 millisecond", ms, ""},
		{"3 milliseconds", 3 * ms, ""},
		{"1 microsecond", us, ""},
		{"7 microseconds", 7 * us, ""},
		{"007 seconds", 7 * second, ""},
		{"1.50 seconds", 1500 * ms, ""},
		{"0.5 days", 12 * hour, ""},
		{"0.000001 seconds", us, ""},
		{"1.000000000000000000000 seconds", second, ""},
		{"0.0000000000001 day", 0, "INVALID_VALUE"},
		{"0.0000000000005 day", 0, "INVALID_VALUE"},
		{"0.000000000003125 days", 0, "INVALID_VALUE"},
		{"0.0000000000125 day", 0, "INVALID_VALUE"},
		// 13 digits of a fraction of a day can be whole microseconds.
		{"0.0000000003125 days", 27 * us, ""},
		{"0.00000000125 day", 108 * us, ""},
		{"1 day -24 hours", 0, ""},
		{"-0 seconds", 0, ""},
		{"1  day   2 hours", day + 2*hour, ""},
		{"3652500 days", MaxIntervalMicros, ""},
		{"-3652500 days", -MaxIntervalMicros, ""},
		{"315576000000 seconds", MaxIntervalMicros, ""},
		{"-315576000000000000 microseconds", -MaxIntervalMicros, ""},
		{"3652500 days 1 microsecond -1 microsecond", MaxIntervalMicros, ""},
		// A term outside the range counts only through the sum.
		{"4000000 days -1000000 days", 3000000 * day, ""},
		{"9223372036854775807 microseconds -9223372036854775807 microseconds", 0, ""},
		{"-9223372036854775808 microseconds 9223372036854775807 microseconds", -us, ""},
		{"0000000000000000000000000001 microsecond", us, ""},
		// A fraction of a microsecond is not cut.
		{"0.0000005 seconds", 0, "INVALID_VALUE"},
		{"1.5 microseconds", 0, "INVALID_VALUE"},
		{"0.0005 milliseconds", 0, "INVALID_VALUE"},
		{"0.0000005 seconds 0.0000005 seconds", 0, "INVALID_VALUE"},
		// The range.
		{"3652500 days 1 microsecond", 0, "VALUE_OUT_OF_RANGE"},
		{"-3652500 days -1 microsecond", 0, "VALUE_OUT_OF_RANGE"},
		{"315576000000.000001 seconds", 0, "VALUE_OUT_OF_RANGE"},
		{"3652501 days", 0, "VALUE_OUT_OF_RANGE"},
		{"9223372036854775807 microseconds", 0, "VALUE_OUT_OF_RANGE"},
		{"-9223372036854775808 microseconds", 0, "VALUE_OUT_OF_RANGE"},
		{"9223372036854775808 microseconds", 0, "VALUE_OUT_OF_RANGE"},
		{"9223372036854775807 microseconds 9223372036854775807 microseconds", 0, "VALUE_OUT_OF_RANGE"},
		{"-9223372036854775808 microseconds -9223372036854775808 microseconds", 0, "VALUE_OUT_OF_RANGE"},
		{"106751992 days", 0, "VALUE_OUT_OF_RANGE"},
		{"99999999999999999999 microseconds", 0, "VALUE_OUT_OF_RANGE"},
		{"1e3 seconds", 0, "INVALID_VALUE"},
		// The form.
		{"", 0, "INVALID_VALUE"},
		{"30", 0, "INVALID_VALUE"},
		{"30 ", 0, "INVALID_VALUE"},
		{"minutes", 0, "INVALID_VALUE"},
		{"30minutes", 0, "INVALID_VALUE"},
		{" 30 minutes", 0, "INVALID_VALUE"},
		{"30 minutes ", 0, "INVALID_VALUE"},
		{"30 Minutes", 0, "INVALID_VALUE"},
		{"30 mins", 0, "INVALID_VALUE"},
		{"30 minutess", 0, "INVALID_VALUE"},
		{"1 month", 0, "INVALID_VALUE"},
		{"1 year", 0, "INVALID_VALUE"},
		{"1 week", 0, "INVALID_VALUE"},
		{"+30 minutes", 0, "INVALID_VALUE"},
		{"- 30 minutes", 0, "INVALID_VALUE"},
		{"--30 minutes", 0, "INVALID_VALUE"},
		{".5 seconds", 0, "INVALID_VALUE"},
		{"5. seconds", 0, "INVALID_VALUE"},
		{"1,000 seconds", 0, "INVALID_VALUE"},
		{"1 day, 2 hours", 0, "INVALID_VALUE"},
		{"1 day2 hours", 0, "INVALID_VALUE"},
		{"1\tday", 0, "INVALID_VALUE"},
		{"1 day\t2 hours", 0, "INVALID_VALUE"},
		{"01:30:00", 0, "INVALID_VALUE"},
		{"PT30M", 0, "INVALID_VALUE"},
	}
	for _, tt := range tests {
		got, err := ParseInterval(tt.text)
		if reason(err) != tt.reason || tt.reason == "" && got.Micros() != tt.want {
			t.Errorf("ParseInterval(%q) = %d, %v, want %d, %q", tt.text, got.Micros(), err, tt.want, tt.reason)
		}
	}
}

// IntervalFromMicros takes the lengths from -MaxIntervalMicros to
// MaxIntervalMicros, and refuses the others.
func TestIntervalFromMicrosTakesItsRange(t *testing.T) {
	for _, tt := range []struct {
		micros int64
		ok     bool
	}{
		{-MaxIntervalMicros, true},
		{MaxIntervalMicros, true},
		{0, true},
		{-MaxIntervalMicros - 1, false},
		{MaxIntervalMicros + 1, false},
		{math.MinInt64, false},
		{math.MaxInt64, false},
	} {
		i, ok := IntervalFromMicros(tt.micros)
		if ok != tt.ok || ok && i.Micros() != tt.micros {
			t.Errorf("IntervalFromMicros(%d) = %d, %v, want ok %v", tt.micros, i.Micros(), ok, tt.ok)
		}
	}
}

// mustInterval returns the interval of micros microseconds, which is in the
// range of INTERVAL.
func mustInterval(t *testing.T, micros int64) Interval {
	t.Helper()
	i, ok := IntervalFromMicros(micros)
	if !ok {
		t.Fatalf("IntervalFromMicros(%d) is outside the range", micros)
	}
	return i
}

// TestFormatThenParseInterval checks that the text of an interval names the
// interval, for random intervals and the ends of the range.
func TestFormatThenParseInterval(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	values := []int64{-MaxIntervalMicros, -MaxIntervalMicros + 1, MaxIntervalMicros, MaxIntervalMicros - 1, -1, 0, 1, day, -day}
	for range 5000 {
		values = append(values, r.Int64N(2*MaxIntervalMicros+1)-MaxIntervalMicros, r.Int64N(2*day)-day, r.Int64N(2*second)-second)
	}
	for _, v := range values {
		text := mustInterval(t, v).Format()
		if got, err := ParseInterval(text); err != nil || got.Micros() != v {
			t.Errorf("ParseInterval(%q) = %d, %v, want %d", text, got.Micros(), err, v)
		}
	}
}
