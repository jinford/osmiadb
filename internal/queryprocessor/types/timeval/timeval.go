// Package timeval holds the values of TIMESTAMP, DATE, and INTERVAL, and
// their text forms.
//
// A Timestamp is an instant: a count of microseconds since
// 1970-01-01T00:00:00Z, from 0001-01-01T00:00:00Z to
// 9999-12-31T23:59:59.999999Z. A Date is a count of days since 1970-01-01 on
// the proleptic Gregorian calendar, from 0001-01-01 to 9999-12-31. An
// Interval is a count of microseconds, from -315,576,000,000 to
// 315,576,000,000 seconds. A Timestamp, a Date, or an Interval exists only
// inside its range, because every function that makes one checks the range.
//
// A Zone is the time zone argument of a TIMESTAMP type. It gives the offset
// that the text of a Timestamp has, the reading of a text without an
// offset, and the calendar of the conversion between Timestamp and Date.
// The zones come from the embedded time zone data of package tzdata.
//
// A function that fails returns a *dberr.Error. Its reason is INVALID_VALUE
// when a text or a value is malformed, and VALUE_OUT_OF_RANGE when a value
// is outside the range of its type. Its message names positions in the
// text and limits, and never the text or the value. The caller can add
// fields of the metadata with With.
//
// The values have no String method, so that a value does not reach the
// text of an error or a log line through fmt.
package timeval

import (
	"time"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/tzdata"
)

const (
	microsPerSecond = 1_000_000
	secondsPerDay   = 86_400
	microsPerDay    = secondsPerDay * microsPerSecond

	// minDays and maxDays are the days of 0001-01-01 and 9999-12-31.
	minDays = -719_162
	maxDays = 2_932_896

	// minMicros and maxMicros are the instants 0001-01-01T00:00:00Z and
	// 9999-12-31T23:59:59.999999Z.
	minMicros = minDays * microsPerDay
	maxMicros = (maxDays+1)*microsPerDay - 1
)

// Zone is the time zone of a TIMESTAMP type. The zero Zone is the type
// without a time zone argument: its times are in UTC, and its text writes
// the offset as Z. Two Zones are equal with == when they have the same
// name.
type Zone struct {
	loc *time.Location
}

// LoadZone returns the zone of the IANA name, such as "Asia/Tokyo". It fails
// with INVALID_VALUE when the embedded time zone data has no zone of that
// name.
func LoadZone(name string) (Zone, error) {
	loc, ok := tzdata.LoadLocation(name)
	if !ok {
		return Zone{}, dberr.New(reasons.InvalidValue, "the time zone is not a name of the IANA Time Zone Database that the server has; a name is case-sensitive, such as Asia/Tokyo")
	}
	return Zone{loc: loc}, nil
}

// Name returns the IANA name of the zone. ok is false for the zero Zone.
func (z Zone) Name() (name string, ok bool) {
	if z.loc == nil {
		return "", false
	}
	return z.loc.String(), true
}

// offset returns the offset of the zone from UTC at the instant sec, in Unix
// seconds.
func (z Zone) offset(sec int64) int64 {
	if z.loc == nil {
		return 0
	}
	_, off := time.Unix(sec, 0).In(z.loc).Zone()
	return int64(off)
}

// floorDiv returns a divided by b, rounded toward the past. b is positive.
func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}

func isLeap(y int64) bool { return y%4 == 0 && (y%100 != 0 || y%400 == 0) }

// daysIn returns the number of days of the month m of the year y.
func daysIn(y, m int64) int64 {
	switch m {
	case 2:
		if isLeap(y) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

// daysFromCivil returns the days since 1970-01-01 of the date y-m-d of the
// proleptic Gregorian calendar. y is from 0 to 99999.
func daysFromCivil(y, m, d int64) int64 {
	if m <= 2 {
		y--
	}
	// The calendar repeats every 400 years, which start on March 1.
	era := floorDiv(y, 400)
	yoe := y - era*400
	doy := (153*((m+9)%12)+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146_097 + doe - 719_468
}

// civilFromDays returns the date of the proleptic Gregorian calendar that is
// days after 1970-01-01.
func civilFromDays(days int64) (y, m, d int64) {
	z := days + 719_468
	era := floorDiv(z, 146_097)
	doe := z - era*146_097
	yoe := (doe - doe/1460 + doe/36_524 - doe/146_096) / 365
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d = doy - (153*mp+2)/5 + 1
	m = mp + 3
	if m > 12 {
		m -= 12
	}
	y = yoe + era*400
	if m <= 2 {
		y++
	}
	return y, m, d
}

// appendDigits appends n with exactly width digits. n is not negative and
// has at most width digits.
func appendDigits(b []byte, n int64, width int) []byte {
	var buf [20]byte
	i := len(buf)
	for range width {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return append(b, buf[i:]...)
}

// digits returns the number of decimal digits of n, which is not negative.
func digits(n int64) int {
	d := 1
	for ; n >= 10; n /= 10 {
		d++
	}
	return d
}

// appendDate appends the date y-m-d as YYYY-MM-DD. The year 10000 has 5
// digits.
func appendDate(b []byte, y, m, d int64) []byte {
	b = appendDigits(b, y, max(4, digits(y)))
	b = append(b, '-')
	b = appendDigits(b, m, 2)
	b = append(b, '-')
	return appendDigits(b, d, 2)
}

// fault is the first place where a text breaks its form. The zero fault is
// a text that follows its form.
type fault struct {
	kind faultKind
	// at is the byte offset in the text, counted from 0.
	at int
}

type faultKind uint8

const (
	// short is a text that ends before its form does.
	short faultKind = iota + 1
	needDigit
	needDash
	needT
	needColon
	needOffset
	// long is a text that goes on after its form ends.
	long
	badMonth
	badDay
	badHour
	badMinute
	badSecond
	longFraction
	badOffset
	// zeroYear is a year of 5 digits that begins with 0.
	zeroYear
)

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// civil is a date and a time of day that a text holds, before any check of
// their ranges.
type civil struct {
	year, month, day, hour, minute, second int64
	// micros is the fraction of the second, in whole microseconds.
	micros int64
}

// scanDate reads YYYY-MM-DD at the start of s into c, and returns the
// length of the date. When long is true, the year can have 5 digits that do
// not begin with 0.
func scanDate(s string, c *civil, long bool) (int, fault) {
	y := 4
	if long && len(s) > 4 && isDigit(s[4]) {
		if s[0] == '0' {
			return 0, fault{zeroYear, 0}
		}
		y = 5
	}
	if f := scanForm(s, 0, "ddddd"[:y]+"-dd-dd"); f != (fault{}) {
		return 0, f
	}
	c.year, c.month, c.day = number(s[0:y]), number(s[y+1:y+3]), number(s[y+4:y+6])
	if c.month < 1 || c.month > 12 {
		return 0, fault{badMonth, y + 1}
	}
	if c.day < 1 || c.day > daysIn(c.year, c.month) {
		return 0, fault{badDay, y + 4}
	}
	return y + 6, fault{}
}

// scanForm checks that s has the form at the offset at. In form, d is a
// digit, T is 'T' or a space, and any other byte is that byte.
func scanForm(s string, at int, form string) fault {
	for i := range len(form) {
		p := at + i
		if p >= len(s) {
			return fault{short, p}
		}
		switch c := s[p]; form[i] {
		case 'd':
			if !isDigit(c) {
				return fault{needDigit, p}
			}
		case 'T':
			if c != 'T' && c != ' ' {
				return fault{needT, p}
			}
		case '-':
			if c != '-' {
				return fault{needDash, p}
			}
		case ':':
			if c != ':' {
				return fault{needColon, p}
			}
		}
	}
	return fault{}
}

// number returns the value of a run of decimal digits that fits in an int64.
func number(s string) int64 {
	n := int64(0)
	for i := range len(s) {
		n = n*10 + int64(s[i]-'0')
	}
	return n
}
