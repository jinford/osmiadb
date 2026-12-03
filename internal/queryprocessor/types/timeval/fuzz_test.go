package timeval

import "testing"

// FuzzParseTimestamp checks that ParseTimestamp fails only with its reasons,
// and that the text of each instant that it reads names the same instant.
func FuzzParseTimestamp(f *testing.F) {
	for _, s := range []string{
		"2026-01-15T09:00:00+09:00", "2026-01-15 00:00:00.123456789Z",
		"2024-03-10T02:30:00", "2024-11-03T01:30:00", "10000-01-01T08:59:59.999999+09:00",
		"0000-12-31T19:03:58", "1990-12-31T23:59:60Z", "",
	} {
		f.Add(s, false)
		f.Add(s, true)
	}
	newYork := zone(f, "America/New_York")
	f.Fuzz(func(t *testing.T, s string, zoned bool) {
		z := Zone{}
		if zoned {
			z = newYork
		}
		ts, err := ParseTimestamp(s, z)
		if err != nil {
			if !isReason(reason(err)) {
				t.Fatalf("ParseTimestamp(%q) failed with %v, not INVALID_VALUE or VALUE_OUT_OF_RANGE", s, err)
			}
			return
		}
		for _, z := range []Zone{z, {}} {
			text := ts.Format(z)
			if got, err := ParseTimestamp(text, z); err != nil || got != ts {
				t.Fatalf("ParseTimestamp(%q) = %d, %v, want %d, the value of %q", text, got.Micros(), err, ts.Micros(), s)
			}
		}
	})
}

// FuzzParseDate checks that ParseDate fails only with its reasons, and that
// it reads only the text that Format writes.
func FuzzParseDate(f *testing.F) {
	for _, s := range []string{"2026-01-15", "2026-02-30", "0000-01-01", "9999-12-31", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		d, err := ParseDate(s)
		if err != nil {
			if !isReason(reason(err)) {
				t.Fatalf("ParseDate(%q) failed with %v, not INVALID_VALUE or VALUE_OUT_OF_RANGE", s, err)
			}
			return
		}
		if text := d.Format(); text != s {
			t.Fatalf("Format() of ParseDate(%q) = %q", s, text)
		}
	})
}

// FuzzParseInterval checks that ParseInterval fails only with its reasons,
// that each interval that it reads is in the range of INTERVAL, and that
// the text of each interval that it reads names the same interval.
func FuzzParseInterval(f *testing.F) {
	for _, s := range []string{
		"30 minutes", "-1 day", "1 day 2 hours 30 seconds", "1.5 seconds", "-1 hour -30 minutes",
		"0.0000000003125 days", "3652500 days", "9223372036854775807 microseconds", "0.0000005 seconds", "",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		i, err := ParseInterval(s)
		if err != nil {
			if !isReason(reason(err)) {
				t.Fatalf("ParseInterval(%q) failed with %v, not INVALID_VALUE or VALUE_OUT_OF_RANGE", s, err)
			}
			return
		}
		if i.Micros() < -MaxIntervalMicros || i.Micros() > MaxIntervalMicros {
			t.Fatalf("ParseInterval(%q) = %d, outside the range of INTERVAL", s, i.Micros())
		}
		text := i.Format()
		if got, err := ParseInterval(text); err != nil || got != i {
			t.Fatalf("ParseInterval(%q) = %d, %v, want %d, the value of %q", text, got.Micros(), err, i.Micros(), s)
		}
	})
}
