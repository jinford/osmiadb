package timeval

import (
	"fmt"
	"math"
	"math/bits"
	"strconv"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// Interval is an INTERVAL: a length of time in microseconds, which can be
// negative, from -MaxIntervalMicros to MaxIntervalMicros. A day is always
// 24 hours. Two Intervals are equal with == when they have the same length.
type Interval struct {
	micros int64
}

// MaxIntervalMicros is the length of the longest INTERVAL, 315,576,000,000
// seconds, in microseconds. It is the range of google.protobuf.Duration, so
// that every INTERVAL has a Duration, also in the JSON of Protobuf. The
// shortest INTERVAL is -MaxIntervalMicros.
const MaxIntervalMicros = 315_576_000_000 * microsPerSecond

// intervalRange names the range of INTERVAL in the messages.
const intervalRange = "the range of INTERVAL, -315576000000 to 315576000000 seconds"

// IntervalFromMicros returns the interval of micros microseconds. ok is
// false when micros is outside the range of INTERVAL.
func IntervalFromMicros(micros int64) (i Interval, ok bool) {
	if micros < -MaxIntervalMicros || micros > MaxIntervalMicros {
		return Interval{}, false
	}
	return Interval{micros: micros}, true
}

// Micros returns the length in microseconds.
func (i Interval) Micros() int64 { return i.micros }

// The units of the text of an INTERVAL, in microseconds.
const (
	microsPerMinute = 60 * microsPerSecond
	microsPerHour   = 60 * microsPerMinute
)

// AppendFormat appends the text of the interval: the terms of days, hours,
// minutes, and seconds, in this order, without the terms that are 0. A
// fraction of a second is a decimal fraction of the seconds, without
// trailing zeros. The unit of a term whose number is 1 is singular, and the
// others are plural. Every term of a negative interval has '-'. The
// interval 0 is "0 seconds".
func (i Interval) AppendFormat(b []byte) []byte {
	if i.micros == 0 {
		return append(b, "0 seconds"...)
	}
	m := uint64(i.micros)
	if i.micros < 0 {
		m = uint64(-i.micros)
	}
	first := true
	term := func(n, micros uint64, unit string) {
		if n == 0 && micros == 0 {
			return
		}
		if !first {
			b = append(b, ' ')
		}
		first = false
		if i.micros < 0 {
			b = append(b, '-')
		}
		b = strconv.AppendUint(b, n, 10)
		if micros != 0 {
			b = append(b, '.')
			start := len(b)
			b = appendDigits(b, int64(micros), 6)
			for len(b) > start && b[len(b)-1] == '0' {
				b = b[:len(b)-1]
			}
		}
		b = append(b, ' ')
		b = append(b, unit...)
		if n != 1 || micros != 0 {
			b = append(b, 's')
		}
	}
	term(m/microsPerDay, 0, "day")
	term(m%microsPerDay/microsPerHour, 0, "hour")
	term(m%microsPerHour/microsPerMinute, 0, "minute")
	sec := m % microsPerMinute
	term(sec/microsPerSecond, sec%microsPerSecond, "second")
	return b
}

// Format returns the text of the interval, as AppendFormat writes it.
func (i Interval) Format() string { return string(i.AppendFormat(nil)) }

// units are the units of the text of an INTERVAL, with their length in
// microseconds.
var units = map[string]uint64{
	"day": microsPerDay, "days": microsPerDay,
	"hour": microsPerHour, "hours": microsPerHour,
	"minute": microsPerMinute, "minutes": microsPerMinute,
	"second": microsPerSecond, "seconds": microsPerSecond,
	"millisecond": 1000, "milliseconds": 1000,
	"microsecond": 1, "microseconds": 1,
}

// ParseInterval reads the text of an interval: one or more terms, each a
// number and a unit, with spaces between the terms and between the number
// and the unit. The interval is the sum of the terms.
//
//   - A number is decimal, with an optional '-' before it and an optional
//     fraction after a '.'. Leading zeros are accepted.
//   - A unit is day, hour, minute, second, millisecond, or microsecond, in
//     lowercase, with or without a plural 's'.
//   - A space is U+0020. The text has no space before its first term or
//     after its last term.
//
// It fails with INVALID_VALUE when s breaks the form, or a term is not a
// whole number of microseconds. It fails with VALUE_OUT_OF_RANGE when the
// sum is outside the range of INTERVAL. A term outside the range counts
// only through the sum, so 4000000 days -1000000 days is 3000000 days.
func ParseInterval(s string) (Interval, error) {
	if s == "" {
		return Interval{}, dberr.New(reasons.InvalidValue, "the INTERVAL text is empty; write one or more terms such as 30 minutes")
	}
	// The sum is a 128-bit integer, so that terms can cancel each other.
	var hi int64
	var lo uint64
	for at := 0; ; {
		micros, end, err := scanTerm(s, at)
		if err != nil {
			return Interval{}, err
		}
		var carry uint64
		lo, carry = bits.Add64(lo, uint64(micros), 0)
		hi += int64(carry) + micros>>63
		if end == len(s) {
			break
		}
		if at = skipSpaces(s, end); at == end || at == len(s) {
			return Interval{}, intervalFault(needSpace, at)
		}
	}
	i, ok := IntervalFromMicros(int64(lo))
	if hi != int64(lo)>>63 || !ok {
		return Interval{}, dberr.New(reasons.ValueOutOfRange, "the INTERVAL text is outside "+intervalRange)
	}
	return i, nil
}

// scanTerm reads the term at the offset at of s, and returns its length in
// microseconds and the offset after it.
func scanTerm(s string, at int) (micros int64, end int, err error) {
	start := at
	negative := at < len(s) && s[at] == '-'
	if negative {
		at++
	}
	intStart := at
	for at < len(s) && isDigit(s[at]) {
		at++
	}
	if at == intStart {
		return 0, 0, intervalFault(needNumber, at)
	}
	intDigits := s[intStart:at]
	var fracDigits string
	if at < len(s) && s[at] == '.' {
		at++
		fracStart := at
		for at < len(s) && isDigit(s[at]) {
			at++
		}
		if at == fracStart {
			return 0, 0, intervalFault(needNumber, at)
		}
		fracDigits = s[fracStart:at]
	}
	unitStart := skipSpaces(s, at)
	if unitStart == at {
		return 0, 0, intervalFault(needSpace, at)
	}
	at = unitStart
	for at < len(s) && s[at] != ' ' {
		at++
	}
	unit, ok := units[s[unitStart:at]]
	if !ok {
		return 0, 0, intervalFault(badUnit, unitStart)
	}
	m, exact, fits := termMicros(intDigits, fracDigits, unit)
	switch {
	case !exact:
		return 0, 0, intervalFault(subMicro, start)
	case !fits || m > math.MaxInt64 && (!negative || m != 1<<63):
		// The sum of the terms is an int64, which holds the range of
		// INTERVAL with a wide margin.
		return 0, 0, dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("the term of the INTERVAL text at the position %d is outside "+intervalRange, start))
	}
	if negative {
		return int64(-m), at, nil
	}
	return int64(m), at, nil
}

// termMicros returns the magnitude in microseconds of the number with the
// integer digits intDigits and the fraction digits fracDigits, of the unit
// of unit microseconds. exact is false when the magnitude has a fraction of
// a microsecond. fits is false when it is more than 1<<63.
func termMicros(intDigits, fracDigits string, unit uint64) (m uint64, exact, fits bool) {
	for len(intDigits) > 1 && intDigits[0] == '0' {
		intDigits = intDigits[1:]
	}
	for len(fracDigits) > 0 && fracDigits[len(fracDigits)-1] == '0' {
		fracDigits = fracDigits[:len(fracDigits)-1]
	}
	// A unit is 2^a 5^b times a factor prime to 10, with a and b at most
	// 13. A fraction of more than 13 digits whose last digit is not 0
	// leaves a part of a microsecond.
	if len(fracDigits) > 13 {
		return 0, false, true
	}
	var frac uint64
	if len(fracDigits) > 0 {
		f, _ := strconv.ParseUint(fracDigits, 10, 64)
		h, l := bits.Mul64(f, unit)
		q, r := bits.Div64(h, l, pow10(len(fracDigits)))
		if r != 0 {
			return 0, false, true
		}
		frac = q
	}
	// 20 digits exceed 1<<63, and every unit is 1 microsecond or more.
	if len(intDigits) > 19 {
		return 0, true, false
	}
	n, _ := strconv.ParseUint(intDigits, 10, 64)
	h, l := bits.Mul64(n, unit)
	sum, carry := bits.Add64(l, frac, 0)
	if h != 0 || carry != 0 || sum > 1<<63 {
		return 0, true, false
	}
	return sum, true, true
}

func pow10(n int) uint64 {
	p := uint64(1)
	for range n {
		p *= 10
	}
	return p
}

// skipSpaces returns the offset of the first byte at or after at that is
// not a space.
func skipSpaces(s string, at int) int {
	for at < len(s) && s[at] == ' ' {
		at++
	}
	return at
}

// intervalFaultKind is a way in which the text of an INTERVAL breaks its
// form.
type intervalFaultKind uint8

const (
	needNumber intervalFaultKind = iota
	needSpace
	badUnit
	subMicro
)

// intervalFault returns the INVALID_VALUE error of a fault at the offset at
// of the text of an INTERVAL.
func intervalFault(kind intervalFaultKind, at int) error {
	switch kind {
	case needNumber:
		return dberr.New(reasons.InvalidValue, fmt.Sprintf("the INTERVAL text needs a number at the position %d, in terms such as 1 day 2 hours", at))
	case needSpace:
		return dberr.New(reasons.InvalidValue, fmt.Sprintf("the INTERVAL text needs a space and a term at the position %d, in terms such as 1 day 2 hours", at))
	case badUnit:
		return dberr.New(reasons.InvalidValue, fmt.Sprintf("the INTERVAL text has a unit at the position %d that is not day, hour, minute, second, millisecond, or microsecond, in lowercase", at))
	case subMicro:
	}
	return dberr.New(reasons.InvalidValue, fmt.Sprintf("the term of the INTERVAL text at the position %d has a fraction of a microsecond", at))
}
