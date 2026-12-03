package tzdata

import (
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/tzdata/tzdatatest"
)

// expected returns the resolution of wall that the source gives.
func expected(z tzdatatest.Zone, wall int64) Resolution {
	found := z.Instants(wall)
	switch len(found) {
	case 0:
		at, _ := z.Jump(wall)
		return Resolution{Occurrence: Skipped, First: at, Last: at}
	case 1:
		return Resolution{Occurrence: Once, First: found[0], Last: found[0]}
	}
	return Resolution{Occurrence: Repeated, First: found[0], Last: found[len(found)-1]}
}

// TestResolveAgreesWithTheSource resolves the wall times around each change
// of the offset of each zone, and compares the result with the changes that
// the source files give.
func TestResolveAgreesWithTheSource(t *testing.T) {
	s := source(t)
	for _, name := range names() {
		loc, _ := LoadLocation(name)
		z, err := s.Zone(name, 2100)
		if err != nil {
			t.Fatal(err)
		}
		before := z.Initial
		for _, c := range z.Changes {
			low, high := c.At+min(before, c.Offset), c.At+max(before, c.Offset)
			for _, wall := range []int64{low - 1, low, (low + high) / 2, high - 1, high} {
				if got, want := Resolve(loc, wall), expected(z, wall); got != want {
					t.Errorf("%s: Resolve(%s) = %+v, want %+v", name, time.Unix(wall, 0).UTC().Format(time.DateTime), got, want)
				}
			}
			before = c.Offset
		}
	}
}

func TestResolve(t *testing.T) {
	at := func(s string) int64 {
		u, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return u.Unix()
	}
	tests := []struct {
		name, zone, wall string
		want             Resolution
	}{
		{"an ordinary time", "Asia/Tokyo", "2026-01-15T09:00:00Z",
			Resolution{Once, at("2026-01-15T00:00:00Z"), at("2026-01-15T00:00:00Z")}},
		{"the start of daylight saving time", "America/New_York", "2024-03-10T02:30:00Z",
			Resolution{Skipped, at("2024-03-10T07:00:00Z"), at("2024-03-10T07:00:00Z")}},
		{"the end of daylight saving time", "America/New_York", "2024-11-03T01:30:00Z",
			Resolution{Repeated, at("2024-11-03T05:30:00Z"), at("2024-11-03T06:30:00Z")}},
		{"a change of 30 minutes", "Australia/Lord_Howe", "2024-04-07T01:45:00Z",
			Resolution{Repeated, at("2024-04-06T14:45:00Z"), at("2024-04-06T15:15:00Z")}},
		{"a skipped day", "Pacific/Apia", "2011-12-30T12:00:00Z",
			Resolution{Skipped, at("2011-12-30T10:00:00Z"), at("2011-12-30T10:00:00Z")}},
		{"a local mean time of seconds", "Africa/Monrovia", "1950-06-01T12:00:00Z",
			Resolution{Once, at("1950-06-01T12:44:30Z"), at("1950-06-01T12:44:30Z")}},
		// The rule at the end of the data gives these times. Go ends its
		// period of the last day of a leap year before the day.
		{"the last day of a leap year", "America/New_York", "2024-12-31T12:00:00Z",
			Resolution{Once, at("2024-12-31T17:00:00Z"), at("2024-12-31T17:00:00Z")}},
		{"the first year", "America/New_York", "0001-01-01T00:00:00Z",
			Resolution{Once, at("0001-01-01T04:56:02Z"), at("0001-01-01T04:56:02Z")}},
		{"the last year", "Pacific/Kiritimati", "9999-12-31T23:00:00Z",
			Resolution{Once, at("9999-12-31T09:00:00Z"), at("9999-12-31T09:00:00Z")}},
	}
	for _, tt := range tests {
		loc, ok := LoadLocation(tt.zone)
		if !ok {
			t.Fatalf("no zone %s", tt.zone)
		}
		if got := Resolve(loc, at(tt.wall)); got != tt.want {
			t.Errorf("%s: Resolve(%s, %s) = %+v, want %+v", tt.name, tt.zone, tt.wall, got, tt.want)
		}
	}
}
