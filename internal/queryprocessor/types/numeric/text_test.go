package numeric_test

import (
	"math"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/numeric"
)

func TestBool(t *testing.T) {
	for _, tt := range []struct {
		text string
		want bool
	}{
		{"true", true}, {"TRUE", true}, {"True", true}, {"tRuE", true},
		{"false", false}, {"FALSE", false}, {"False", false}, {"fAlSe", false},
	} {
		got, err := numeric.ParseBool(tt.text)
		if err != nil || got != tt.want {
			t.Errorf("ParseBool(%q) = %t, %v, want %t", tt.text, got, err, tt.want)
		}
	}
	// ſ is a letter whose upper case is S, and K is the Kelvin sign.
	for _, s := range []string{"", "t", "1", "0", "yes", "on", " true", "true ", "truee", "falſe", "Krue", "tru\x00", "'true'"} {
		if _, err := numeric.ParseBool(s); reasonOf(err) != reasons.InvalidValue {
			t.Errorf("ParseBool(%q): %v, want INVALID_VALUE", s, err)
		}
	}
	if got := numeric.FormatBool(true); got != "true" {
		t.Errorf("FormatBool(true) = %q", got)
	}
	if got := numeric.FormatBool(false); got != "false" {
		t.Errorf("FormatBool(false) = %q", got)
	}
}

// randomInteger returns a text of an integer of up to 22 digits, with zeros
// at the start and a sign at times, and its value.
func randomInteger(r *rand.Rand) (string, *big.Int) {
	var b strings.Builder
	switch r.IntN(3) {
	case 1:
		b.WriteByte('+')
	case 2:
		b.WriteByte('-')
	}
	if r.IntN(5) == 0 {
		b.WriteString(strings.Repeat("0", 1+r.IntN(3)))
	}
	n := 1 + r.IntN(22)
	for range n {
		b.WriteByte(byte('0' + r.IntN(10)))
	}
	v, _ := new(big.Int).SetString(strings.TrimPrefix(b.String(), "+"), 10)
	return b.String(), v
}

func TestParseInt64AndUint64(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 1))
	for range 20000 {
		s, v := randomInteger(r)
		i, err := numeric.ParseInt64(s)
		switch {
		case !inInt64(v):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("ParseInt64(%q): %v, want VALUE_OUT_OF_RANGE", s, err)
			}
		case err != nil || big.NewInt(i).Cmp(v) != 0:
			t.Errorf("ParseInt64(%q) = %d, %v, want %s", s, i, err, v)
		}
		u, err := numeric.ParseUint64(s)
		switch {
		case !inUint64(v):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("ParseUint64(%q): %v, want VALUE_OUT_OF_RANGE", s, err)
			}
		case err != nil || new(big.Int).SetUint64(u).Cmp(v) != 0:
			t.Errorf("ParseUint64(%q) = %d, %v, want %s", s, u, err, v)
		}
	}
}

func TestIntegerEdges(t *testing.T) {
	for _, tt := range []struct {
		text string
		want int64
	}{
		{"9223372036854775807", math.MaxInt64},
		{"-9223372036854775808", math.MinInt64},
		{"+9223372036854775807", math.MaxInt64},
		{"007", 7},
		{"-0", 0},
		{"+0", 0},
		{"0000000000000000000000000000001", 1},
	} {
		if got, err := numeric.ParseInt64(tt.text); err != nil || got != tt.want {
			t.Errorf("ParseInt64(%q) = %d, %v, want %d", tt.text, got, err, tt.want)
		}
	}
	for _, tt := range []struct {
		text string
		want uint64
	}{
		{"18446744073709551615", math.MaxUint64},
		{"+18446744073709551615", math.MaxUint64},
		{"-0", 0},
		{"-000", 0},
		{"007", 7},
	} {
		if got, err := numeric.ParseUint64(tt.text); err != nil || got != tt.want {
			t.Errorf("ParseUint64(%q) = %d, %v, want %d", tt.text, got, err, tt.want)
		}
	}
	for _, s := range []string{"9223372036854775808", "-9223372036854775809", "99999999999999999999999"} {
		if _, err := numeric.ParseInt64(s); reasonOf(err) != reasons.ValueOutOfRange {
			t.Errorf("ParseInt64(%q): %v, want VALUE_OUT_OF_RANGE", s, err)
		}
	}
	for _, s := range []string{"18446744073709551616", "-1", "-18446744073709551615"} {
		if _, err := numeric.ParseUint64(s); reasonOf(err) != reasons.ValueOutOfRange {
			t.Errorf("ParseUint64(%q): %v, want VALUE_OUT_OF_RANGE", s, err)
		}
	}
	for _, s := range []string{"", "+", "-", "1.0", "1.", ".1", "1e2", " 1", "1 ", "1_000", "1,000", "0x10", "--1", "+-1", "1-", "١", "１", "NaN"} {
		if _, err := numeric.ParseInt64(s); reasonOf(err) != reasons.InvalidValue {
			t.Errorf("ParseInt64(%q): %v, want INVALID_VALUE", s, err)
		}
		if _, err := numeric.ParseUint64(s); reasonOf(err) != reasons.InvalidValue {
			t.Errorf("ParseUint64(%q): %v, want INVALID_VALUE", s, err)
		}
	}
}

func TestFormatInt64AndUint64(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 2))
	ints := []int64{0, 1, -1, math.MaxInt64, math.MinInt64}
	uints := []uint64{0, 1, math.MaxUint64}
	for range 1000 {
		ints = append(ints, int64(r.Uint64())>>r.IntN(64))
		uints = append(uints, r.Uint64()>>r.IntN(64))
	}
	for _, i := range ints {
		if got, want := numeric.FormatInt64(i), big.NewInt(i).String(); got != want {
			t.Errorf("FormatInt64(%d) = %q, want %q", i, got, want)
		}
	}
	for _, u := range uints {
		if got, want := numeric.FormatUint64(u), new(big.Int).SetUint64(u).String(); got != want {
			t.Errorf("FormatUint64(%d) = %q, want %q", u, got, want)
		}
	}
}

func TestFloat64(t *testing.T) {
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := numeric.Float64(f); reasonOf(err) != reasons.ValueOutOfRange {
			t.Errorf("Float64(%v): %v, want VALUE_OUT_OF_RANGE", f, err)
		}
	}
	if got, err := numeric.Float64(math.Copysign(0, -1)); err != nil || math.Float64bits(got) != 0 {
		t.Errorf("Float64(-0.0) = %v, %v, want 0.0", got, err)
	}
	for _, f := range []float64{1.5, -1.5, math.SmallestNonzeroFloat64, -math.MaxFloat64} {
		if got, err := numeric.Float64(f); err != nil || got != f {
			t.Errorf("Float64(%v) = %v, %v", f, got, err)
		}
	}
}

func TestParseFloat64Edges(t *testing.T) {
	for _, tt := range []struct {
		text string
		want float64
	}{
		{"0", 0},
		{"-0", 0},
		{"-0.0e5", 0},
		{"1.5", 1.5},
		{"1.5e2", 150},
		{".5E+3", 500},
		{"5.", 5},
		{"+1.5", 1.5},
		{"1e-400", 0},
		{"-1e-400", 0},
		{"5e-324", math.SmallestNonzeroFloat64},
		{"-5e-324", -math.SmallestNonzeroFloat64},
		{"2.4703282292062327e-324", 0},
		{"2.4703282292062328e-324", math.SmallestNonzeroFloat64},
		{"1.7976931348623157e308", math.MaxFloat64},
		{"9007199254740993", 9007199254740992},
		{"9007199254740993.0000000000000000000000000000001", 9007199254740994},
		{"1" + strings.Repeat("0", 400) + "e-400", 1},
		{"0." + strings.Repeat("0", 400) + "1e401", 1},
		{"1e-99999999999999999999999", 0},
	} {
		got, err := numeric.ParseFloat64(tt.text)
		if err != nil || got != tt.want || tt.want == 0 && math.Signbit(got) {
			t.Errorf("ParseFloat64(%q) = %v, %v, want %v", tt.text, got, err, tt.want)
		}
	}
	for _, s := range []string{"1e309", "-1e309", "1.7976931348623159e308", "1e99999999999999999999999"} {
		if _, err := numeric.ParseFloat64(s); reasonOf(err) != reasons.ValueOutOfRange {
			t.Errorf("ParseFloat64(%q): %v, want VALUE_OUT_OF_RANGE", s, err)
		}
	}
	for _, s := range []string{
		"", "+", "-", ".", "e5", ".e5", "1e", "1e+", "1e-", "1e5.5", "1.2.3", " 1", "1 ", "1_000", "1,000",
		"0x1p3", "NaN", "nan", "Inf", "-Infinity", "infinity", "1f", "1d", "١", "１", "--1", "1e--5",
	} {
		if _, err := numeric.ParseFloat64(s); reasonOf(err) != reasons.InvalidValue {
			t.Errorf("ParseFloat64(%q): %v, want INVALID_VALUE", s, err)
		}
	}
}
