package timeval

import (
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
)

func TestTimestampRange(t *testing.T) {
	tests := []struct {
		micros int64
		ok     bool
	}{
		{micros(t, "0001-01-01T00:00:00Z"), true},
		{micros(t, "0001-01-01T00:00:00Z") - 1, false},
		{micros(t, "9999-12-31T23:59:59.999999Z"), true},
		{micros(t, "9999-12-31T23:59:59.999999Z") + 1, false},
		{0, true},
		{math.MinInt64, false},
		{math.MaxInt64, false},
	}
	for _, tt := range tests {
		ts, ok := TimestampFromMicros(tt.micros)
		if ok != tt.ok || ok && ts.Micros() != tt.micros {
			t.Errorf("TimestampFromMicros(%d) = %d, %v, want ok %v", tt.micros, ts.Micros(), ok, tt.ok)
		}
	}
}

func TestFormatTimestamp(t *testing.T) {
	tests := []struct {
		instant, zone, want string
	}{
		{"2026-01-15T00:00:00Z", "", "2026-01-15T00:00:00.000000Z"},
		{"2026-01-15T00:00:00Z", "Asia/Tokyo", "2026-01-15T09:00:00.000000+09:00"},
		{"2026-01-15T00:00:00.123456Z", "America/New_York", "2026-01-14T19:00:00.123456-05:00"},
		{"2026-07-15T00:00:00Z", "America/New_York", "2026-07-14T20:00:00.000000-04:00"},
		{"2026-01-15T00:00:00Z", "Europe/London", "2026-01-15T00:00:00.000000+00:00"},
		{"2026-01-15T00:00:00Z", "UTC", "2026-01-15T00:00:00.000000+00:00"},
		{"2026-01-15T00:00:00Z", "Asia/Kathmandu", "2026-01-15T05:45:00.000000+05:45"},
		{"1969-12-31T23:59:59.999999Z", "", "1969-12-31T23:59:59.999999Z"},
		{"0001-01-01T00:00:00Z", "", "0001-01-01T00:00:00.000000Z"},
		{"9999-12-31T23:59:59.999999Z", "", "9999-12-31T23:59:59.999999Z"},
		// An offset with seconds is cut to whole minutes toward 0: Monrovia
		// was -0:44:30, and Amsterdam was +0:19:32.
		{"1950-06-01T12:00:00Z", "Africa/Monrovia", "1950-06-01T11:16:00.000000-00:44"},
		{"1930-01-01T12:00:00Z", "Europe/Amsterdam", "1930-01-01T12:19:00.000000+00:19"},
		// The local mean time of New York at the start of the range was
		// -4:56:02. Its clock read a time of the year 0.
		{"0001-01-01T00:00:00Z", "America/New_York", "0000-12-31T19:04:00.000000-04:56"},
		// A clock ahead of UTC reads a time of the year 10000 at the end of
		// the range.
		{"9999-12-31T23:59:59.999999Z", "Asia/Tokyo", "10000-01-01T08:59:59.999999+09:00"},
		{"9999-12-31T23:59:59.999999Z", "Pacific/Kiritimati", "10000-01-01T13:59:59.999999+14:00"},
		{"9999-12-31T14:59:59.999999Z", "Asia/Tokyo", "9999-12-31T23:59:59.999999+09:00"},
		{"9999-12-31T15:00:00Z", "Asia/Tokyo", "10000-01-01T00:00:00.000000+09:00"},
	}
	for _, tt := range tests {
		if got := timestamp(t, tt.instant).Format(zone(t, tt.zone)); got != tt.want {
			t.Errorf("Format(%s, %q) = %s, want %s", tt.instant, tt.zone, got, tt.want)
		}
	}
}

func TestParseTimestamp(t *testing.T) {
	tests := []struct {
		text, zone string
		// want is the instant, or the reason of the error.
		want string
	}{
		{"2026-01-15T09:00:00+09:00", "", "2026-01-15T00:00:00Z"},
		{"2026-01-15T00:00:00Z", "", "2026-01-15T00:00:00Z"},
		{"2026-01-15 00:00:00Z", "", "2026-01-15T00:00:00Z"},
		{"2026-01-15T00:00:00-00:00", "", "2026-01-15T00:00:00Z"},
		{"2026-01-15T00:00:00+23:59", "", "2026-01-14T00:01:00Z"},
		{"2026-01-15T00:00:00-23:59", "", "2026-01-15T23:59:00Z"},
		{"2026-01-15T00:00:00.5Z", "", "2026-01-15T00:00:00.5Z"},
		{"2026-01-15T00:00:00.123456Z", "", "2026-01-15T00:00:00.123456Z"},
		// The digits after the 6th are cut, toward the past.
		{"2026-01-15T00:00:00.123456789Z", "", "2026-01-15T00:00:00.123456Z"},
		{"1969-12-31T23:59:59.9999999Z", "", "1969-12-31T23:59:59.999999Z"},
		{"2026-01-15T00:00:00.000000000Z", "", "2026-01-15T00:00:00Z"},
		// A zone reads a text without an offset on its clock. A text with
		// an offset is the same instant in every zone.
		{"2026-01-15T09:00:00", "Asia/Tokyo", "2026-01-15T00:00:00Z"},
		{"2026-01-15T09:00:00Z", "Asia/Tokyo", "2026-01-15T09:00:00Z"},
		{"2024-03-10T01:59:59.999999", "America/New_York", "2024-03-10T06:59:59.999999Z"},
		{"2024-03-10T03:00:00", "America/New_York", "2024-03-10T07:00:00Z"},
		{"2024-03-10T02:00:00", "America/New_York", "INVALID_VALUE"},
		{"2024-03-10T02:59:59.999999", "America/New_York", "INVALID_VALUE"},
		{"2024-11-03T01:00:00", "America/New_York", "INVALID_VALUE"},
		{"2024-11-03T01:59:59", "America/New_York", "INVALID_VALUE"},
		{"2024-11-03T01:00:00-04:00", "America/New_York", "2024-11-03T05:00:00Z"},
		{"2024-11-03T01:00:00-05:00", "America/New_York", "2024-11-03T06:00:00Z"},
		{"2024-11-03T00:59:59", "America/New_York", "2024-11-03T04:59:59Z"},
		{"2024-11-03T02:00:00", "America/New_York", "2024-11-03T07:00:00Z"},
		{"2011-12-30T12:00:00", "Pacific/Apia", "INVALID_VALUE"},
		{"2026-01-15T00:00:00", "", "INVALID_VALUE"},
		// The ends of the range, and the year 10000 that a clock ahead of
		// UTC reads.
		{"0001-01-01T00:00:00Z", "", "0001-01-01T00:00:00Z"},
		{"0000-12-31T23:59:59.999999Z", "", "VALUE_OUT_OF_RANGE"},
		{"0000-12-31T23:00:00-01:00", "", "0001-01-01T00:00:00Z"},
		{"0001-01-01T00:59:59+01:00", "", "VALUE_OUT_OF_RANGE"},
		// A text without an offset is a time on the clock of the zone, whose
		// offset was -4:56:02.
		{"0000-12-31T19:03:58", "America/New_York", "0001-01-01T00:00:00Z"},
		{"0000-12-31T19:03:57.999999", "America/New_York", "VALUE_OUT_OF_RANGE"},
		{"0000-12-31T19:04:00-04:56", "America/New_York", "0001-01-01T00:00:00Z"},
		{"9999-12-31T23:59:59.999999Z", "", "9999-12-31T23:59:59.999999Z"},
		{"10000-01-01T00:00:00Z", "", "VALUE_OUT_OF_RANGE"},
		{"10000-01-01T08:59:59.999999+09:00", "", "9999-12-31T23:59:59.999999Z"},
		{"10000-01-01T09:00:00+09:00", "", "VALUE_OUT_OF_RANGE"},
		{"10000-01-01T08:59:59.999999", "Asia/Tokyo", "9999-12-31T23:59:59.999999Z"},
		{"10000-01-01T09:00:00", "Asia/Tokyo", "VALUE_OUT_OF_RANGE"},
		{"10000-01-01T13:59:59.999999+14:00", "", "9999-12-31T23:59:59.999999Z"},
		{"99999-12-31T23:59:59Z", "", "VALUE_OUT_OF_RANGE"},
		{"09999-12-31T23:59:59Z", "", "INVALID_VALUE"},
		{"100000-01-01T00:00:00Z", "", "INVALID_VALUE"},
		// The form.
		{"", "", "INVALID_VALUE"},
		{"2026-01-15", "", "INVALID_VALUE"},
		{"2026-01-15T", "", "INVALID_VALUE"},
		{"2026-01-15T00:00Z", "", "INVALID_VALUE"},
		{"2026-01-15t00:00:00Z", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00z", "", "INVALID_VALUE"},
		{"2026-01-15  00:00:00Z", "", "INVALID_VALUE"},
		{" 2026-01-15T00:00:00Z", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00Z ", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00ZZ", "", "INVALID_VALUE"},
		{"2026-1-15T00:00:00Z", "", "INVALID_VALUE"},
		{"2026/01/15T00:00:00Z", "", "INVALID_VALUE"},
		{"+2026-01-15T00:00:00Z", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00.Z", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00.1234567890Z", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00,5Z", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00+09", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00+0900", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00+09:00:00", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00+24:00", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00+09:60", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00 +09:00", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:00UTC", "", "INVALID_VALUE"},
		{"2026-13-15T00:00:00Z", "", "INVALID_VALUE"},
		{"2026-00-15T00:00:00Z", "", "INVALID_VALUE"},
		{"2026-02-29T00:00:00Z", "", "INVALID_VALUE"},
		{"2024-02-29T00:00:00Z", "", "2024-02-29T00:00:00Z"},
		{"2026-04-31T00:00:00Z", "", "INVALID_VALUE"},
		{"2026-01-00T00:00:00Z", "", "INVALID_VALUE"},
		{"2026-01-15T24:00:00Z", "", "INVALID_VALUE"},
		{"2026-01-15T00:60:00Z", "", "INVALID_VALUE"},
		{"2026-01-15T23:59:60Z", "", "INVALID_VALUE"},
		{"2026-01-15T00:00:61Z", "", "INVALID_VALUE"},
		{"２０２６-01-15T00:00:00Z", "", "INVALID_VALUE"},
	}
	for _, tt := range tests {
		got, err := ParseTimestamp(tt.text, zone(t, tt.zone))
		if isReason(tt.want) {
			if reason(err) != tt.want {
				t.Errorf("ParseTimestamp(%q, %q) = %d, %v, want %s", tt.text, tt.zone, got.Micros(), err, tt.want)
			}
			continue
		}
		if err != nil || got.Micros() != micros(t, tt.want) {
			t.Errorf("ParseTimestamp(%q, %q) = %d, %v, want %s", tt.text, tt.zone, got.Micros(), err, tt.want)
		}
	}
}

// TestParseTimestampReadsTheExamplesOfRFC3339 reads the examples of the
// specification of the text form.
func TestParseTimestampReadsTheExamplesOfRFC3339(t *testing.T) {
	data, err := os.ReadFile("testdata/rfc3339.txt")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		text, want, ok := strings.Cut(line, "\t")
		if !ok {
			t.Fatalf("the line %q has no tab", line)
		}
		n++
		got, err := ParseTimestamp(text, Zone{})
		if err != nil {
			if reason(err) != want {
				t.Errorf("ParseTimestamp(%q) failed with %v, want %s", text, err, want)
			}
			continue
		}
		if s := got.Format(Zone{}); s != want {
			t.Errorf("ParseTimestamp(%q) = %s, want %s", text, s, want)
		}
	}
	if n != 5 {
		t.Fatalf("read %d examples, want 5", n)
	}
}

// roundTripZones are zones with offsets of every kind: none, ahead of and
// behind UTC, daylight saving time, offsets of 30 and 45 minutes, offsets
// with seconds, a skipped day, and the largest offsets.
var roundTripZones = []string{
	"", "UTC", "Asia/Tokyo", "America/New_York", "Europe/London",
	"Australia/Lord_Howe", "Asia/Kathmandu", "Pacific/Chatham",
	"Africa/Monrovia", "Europe/Amsterdam", "Pacific/Apia",
	"Pacific/Kiritimati", "Pacific/Pago_Pago", "America/St_Johns",
	"Asia/Manila",
}

// TestFormatThenParseTimestamp checks that the text of an instant names the
// instant, in each zone, for random instants and the ends of the range.
func TestFormatThenParseTimestamp(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	instants := []int64{minMicros, minMicros + 1, maxMicros - 1, maxMicros, -1, 0, 1}
	for range 2000 {
		instants = append(instants, minMicros+r.Int64N(maxMicros-minMicros+1))
		// Instants near 1970, where the zones change often.
		instants = append(instants, r.Int64N(4e18/1000)-2e18/1000)
	}
	for _, name := range roundTripZones {
		z := zone(t, name)
		for _, m := range instants {
			ts, _ := TimestampFromMicros(m)
			text := ts.Format(z)
			got, err := ParseTimestamp(text, z)
			if err != nil || got != ts {
				t.Errorf("ParseTimestamp(%q, %q) = %d, %v, want %d", text, name, got.Micros(), err, m)
			}
		}
	}
}

func TestTimestampFromUnix(t *testing.T) {
	tests := []struct {
		sec  int64
		nsec int32
		want string
	}{
		{0, 0, "1970-01-01T00:00:00Z"},
		{0, 999_999_999, "1970-01-01T00:00:00.999999Z"},
		{-1, 999_999_500, "1969-12-31T23:59:59.999999Z"},
		{-62135596800, 0, "0001-01-01T00:00:00Z"},
		{253402300799, 999_999_999, "9999-12-31T23:59:59.999999Z"},
		{-62135596801, 999_999_999, "VALUE_OUT_OF_RANGE"},
		{253402300800, 0, "VALUE_OUT_OF_RANGE"},
		{math.MinInt64, 0, "VALUE_OUT_OF_RANGE"},
		{0, -1, "INVALID_VALUE"},
		{0, 1_000_000_000, "INVALID_VALUE"},
	}
	for _, tt := range tests {
		got, err := TimestampFromUnix(tt.sec, tt.nsec)
		if isReason(tt.want) {
			if reason(err) != tt.want {
				t.Errorf("TimestampFromUnix(%d, %d) = %d, %v, want %s", tt.sec, tt.nsec, got.Micros(), err, tt.want)
			}
			continue
		}
		if err != nil || got.Micros() != micros(t, tt.want) {
			t.Errorf("TimestampFromUnix(%d, %d) = %d, %v, want %s", tt.sec, tt.nsec, got.Micros(), err, tt.want)
		}
		if sec, nsec := got.Unix(); sec != tt.sec || nsec != tt.nsec/1000*1000 {
			t.Errorf("Unix() of %s = %d, %d, want %d, %d", tt.want, sec, nsec, tt.sec, tt.nsec/1000*1000)
		}
	}
}

func TestTimestampDate(t *testing.T) {
	tests := []struct {
		instant, zone, want string
	}{
		{"2026-01-15T00:00:00Z", "", "2026-01-15"},
		{"2026-01-15T14:59:59.999999Z", "Asia/Tokyo", "2026-01-15"},
		{"2026-01-15T15:00:00Z", "Asia/Tokyo", "2026-01-16"},
		{"2026-01-15T04:59:59Z", "America/New_York", "2026-01-14"},
		{"1969-12-31T23:59:59.999999Z", "", "1969-12-31"},
		{"0001-01-01T00:00:00Z", "", "0001-01-01"},
		{"9999-12-31T23:59:59.999999Z", "", "9999-12-31"},
		{"0001-01-01T00:00:00Z", "Asia/Tokyo", "0001-01-01"},
		{"9999-12-31T23:59:59.999999Z", "America/New_York", "9999-12-31"},
		// The calendar uses the offset with its seconds: Monrovia was
		// -0:44:30, so 00:44:15Z was 23:59:45 of the day before.
		{"1950-06-02T00:44:15Z", "Africa/Monrovia", "1950-06-01"},
		{"1950-06-02T00:44:30Z", "Africa/Monrovia", "1950-06-02"},
		// The day that the clock of Apia skipped has no instant.
		{"2011-12-30T09:59:59Z", "Pacific/Apia", "2011-12-29"},
		{"2011-12-30T10:00:00Z", "Pacific/Apia", "2011-12-31"},
		{"0001-01-01T00:00:00Z", "America/New_York", "VALUE_OUT_OF_RANGE"},
		{"9999-12-31T15:00:00Z", "Asia/Tokyo", "VALUE_OUT_OF_RANGE"},
	}
	for _, tt := range tests {
		got, err := timestamp(t, tt.instant).Date(zone(t, tt.zone))
		if isReason(tt.want) {
			if reason(err) != tt.want {
				t.Errorf("Date(%s, %q) = %s, %v, want %s", tt.instant, tt.zone, got.Format(), err, tt.want)
			}
			continue
		}
		if err != nil || got.Format() != tt.want {
			t.Errorf("Date(%s, %q) = %s, %v, want %s", tt.instant, tt.zone, got.Format(), err, tt.want)
		}
	}
}

func TestLoadZone(t *testing.T) {
	z := zone(t, "Asia/Tokyo")
	if name, ok := z.Name(); !ok || name != "Asia/Tokyo" {
		t.Errorf("Name() = %q, %v, want Asia/Tokyo", name, ok)
	}
	if z != zone(t, "Asia/Tokyo") || z == zone(t, "Japan") || z == (Zone{}) {
		t.Error("Zones are equal with == only when they have the same name")
	}
	if name, ok := (Zone{}).Name(); ok || name != "" {
		t.Errorf("Name() of the zero Zone = %q, %v, want no name", name, ok)
	}
	for _, name := range []string{"", "Local", "asia/tokyo", "Asia/Tokyo ", "Mars/Olympus_Mons", "+09:00"} {
		if _, err := LoadZone(name); reason(err) != "INVALID_VALUE" {
			t.Errorf("LoadZone(%q) = %v, want INVALID_VALUE", name, err)
		}
	}
}
