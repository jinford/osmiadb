package numeric_test

import (
	"math"
	"math/big"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/decimal"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/numeric"
)

// The tests of the conversions compare each result with the exact value
// that big.Rat computes, or check that the conversion fails with
// VALUE_OUT_OF_RANGE when the target type does not hold the exact value.

// someInt64s returns integers of every size, with the edges of the ranges.
func someInt64s(r *rand.Rand) []int64 {
	v := []int64{0, 1, -1, math.MaxInt64, math.MinInt64, 1 << 53, 1<<53 + 1, -(1<<53 + 1), 1<<63 - 1<<10, 1<<63 - 1<<9}
	for range 3000 {
		v = append(v, int64(r.Uint64())>>r.IntN(64))
	}
	return v
}

func someUint64s(r *rand.Rand) []uint64 {
	v := []uint64{0, 1, math.MaxInt64, 1 << 63, math.MaxUint64, 1<<53 + 1, 1<<64 - 1<<11, 1<<64 - 1<<10}
	for range 3000 {
		v = append(v, r.Uint64()>>r.IntN(64))
	}
	return v
}

// someFloat64s returns FLOAT64 values of every size, with the edges of the
// ranges of the integer types and numbers with fractions.
func someFloat64s(r *rand.Rand) []float64 {
	v := []float64{
		0, 0.5, -0.5, -0.9999999999999999, 1.5, -1.5, 1e-7, 0.1, 123.456, 1e15 + 0.5,
		math.SmallestNonzeroFloat64, math.MaxFloat64, -math.MaxFloat64,
		-(1 << 63), 1 << 63, math.Nextafter(1<<63, 0), math.Nextafter(-(1 << 63), math.Inf(-1)),
		1 << 64, math.Nextafter(1<<64, 0), 1e38, 99999999999999999999999999999999999999,
	}
	for range 3000 {
		var f float64
		switch r.IntN(3) {
		case 0:
			// Any finite FLOAT64.
			for f = math.NaN(); math.IsNaN(f) || math.IsInf(f, 0); {
				f = math.Float64frombits(r.Uint64())
			}
		case 1:
			// Around the range of the integer types.
			f = math.Ldexp(r.Float64(), r.IntN(70))
		default:
			// Short decimal numbers, which fit in a DECIMAL.
			f, _ = strconv.ParseFloat(strconv.Itoa(r.IntN(1000000))+"e-"+strconv.Itoa(r.IntN(10)), 64)
		}
		if r.IntN(2) == 0 {
			f = -f
		}
		v = append(v, f)
	}
	return v
}

// someDecimals returns DECIMAL values of every size, with their exact
// values.
func someDecimals(t *testing.T, r *rand.Rand) ([]decimal.Decimal, []*big.Rat) {
	texts := []string{
		"0", "0.5", "-0.5", "1.5", "-2.5", "9223372036854775807", "-9223372036854775808", "9223372036854775808",
		"-9223372036854775809", "18446744073709551615", "18446744073709551616", "9223372036854775807.5",
		"9007199254740993", strings.Repeat("9", 38), "-" + strings.Repeat("9", 38), "0." + strings.Repeat("9", 38),
	}
	for range 3000 {
		s, _ := randomNumber(r, 0)
		texts = append(texts, s)
	}
	var values []decimal.Decimal
	var rats []*big.Rat
	for _, s := range texts {
		values = append(values, mustDecimal(t, s))
		rats = append(rats, mustRat(t, s))
	}
	return values, rats
}

func TestIntegerToInteger(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 5))
	for _, i := range someInt64s(r) {
		u, err := numeric.Int64ToUint64(i)
		switch {
		case i < 0:
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("Int64ToUint64(%d): %v, want VALUE_OUT_OF_RANGE", i, err)
			}
		case err != nil || new(big.Int).SetUint64(u).Cmp(big.NewInt(i)) != 0:
			t.Errorf("Int64ToUint64(%d) = %d, %v", i, u, err)
		}
	}
	for _, u := range someUint64s(r) {
		i, err := numeric.Uint64ToInt64(u)
		x := new(big.Int).SetUint64(u)
		switch {
		case !inInt64(x):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("Uint64ToInt64(%d): %v, want VALUE_OUT_OF_RANGE", u, err)
			}
		case err != nil || big.NewInt(i).Cmp(x) != 0:
			t.Errorf("Uint64ToInt64(%d) = %d, %v", u, i, err)
		}
	}
}

func TestIntegerToDecimal(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 6))
	check := func(name string, x *big.Int, convert func(p, s int) (decimal.Decimal, error)) {
		t.Helper()
		p := 1 + r.IntN(decimal.MaxDigits)
		s := r.IntN(p + 1)
		v := new(big.Rat).SetInt(x)
		d, err := convert(p, s)
		switch {
		case !fits(v, p, s):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("%s(%s, %d, %d): %v, want VALUE_OUT_OF_RANGE", name, x, p, s, err)
			}
		case err != nil || ratOfDecimal(t, d).Cmp(v) != 0:
			t.Errorf("%s(%s, %d, %d): %v, want %s", name, x, p, s, err, x)
		}
	}
	for _, i := range someInt64s(r) {
		check("Int64ToDecimal", big.NewInt(i), func(p, s int) (decimal.Decimal, error) { return numeric.Int64ToDecimal(i, p, s) })
	}
	for _, u := range someUint64s(r) {
		check("Uint64ToDecimal", new(big.Int).SetUint64(u), func(p, s int) (decimal.Decimal, error) { return numeric.Uint64ToDecimal(u, p, s) })
	}
	if d, err := numeric.Int64ToDecimal(math.MinInt64, 19, 0); err != nil || d.Format(0) != "-9223372036854775808" {
		t.Errorf("Int64ToDecimal(MinInt64, 19, 0) = %v", err)
	}
	if d, err := numeric.Uint64ToDecimal(math.MaxUint64, 38, 18); err != nil || d.Format(18) != "18446744073709551615.000000000000000000" {
		t.Errorf("Uint64ToDecimal(MaxUint64, 38, 18) = %v", err)
	}
	if _, err := numeric.Uint64ToDecimal(math.MaxUint64, 38, 19); reasonOf(err) != reasons.ValueOutOfRange {
		t.Errorf("Uint64ToDecimal(MaxUint64, 38, 19): %v, want VALUE_OUT_OF_RANGE", err)
	}
}

func TestToFloat64TakesTheNearestValue(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 7))
	for _, i := range someInt64s(r) {
		want, _ := nearestFloat64(new(big.Rat).SetInt64(i))
		if got := numeric.Int64ToFloat64(i); got != want {
			t.Errorf("Int64ToFloat64(%d) = %v, want %v", i, got, want)
		}
	}
	for _, u := range someUint64s(r) {
		want, _ := nearestFloat64(new(big.Rat).SetUint64(u))
		if got := numeric.Uint64ToFloat64(u); got != want {
			t.Errorf("Uint64ToFloat64(%d) = %v, want %v", u, got, want)
		}
	}
	values, rats := someDecimals(t, r)
	for i, d := range values {
		want, _ := nearestFloat64(rats[i])
		if got := numeric.DecimalToFloat64(d); math.Float64bits(got) != math.Float64bits(want) {
			t.Errorf("DecimalToFloat64(%s) = %v, want %v", rats[i].RatString(), got, want)
		}
	}
}

func TestDecimalToDecimal(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 8))
	values, rats := someDecimals(t, r)
	for i, d := range values {
		p := 1 + r.IntN(decimal.MaxDigits)
		s := r.IntN(p + 1)
		got, err := numeric.DecimalToDecimal(d, p, s)
		switch {
		case !fits(rats[i], p, s):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("DecimalToDecimal(%s, %d, %d): %v, want VALUE_OUT_OF_RANGE", rats[i].RatString(), p, s, err)
			}
		case err != nil || got != d:
			t.Errorf("DecimalToDecimal(%s, %d, %d): %v, want the same value", rats[i].RatString(), p, s, err)
		}
	}
}

func TestDecimalToInteger(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 9))
	values, rats := someDecimals(t, r)
	for i, d := range values {
		v := rats[i]
		got, err := numeric.DecimalToInt64(d)
		switch {
		case !v.IsInt() || !inInt64(v.Num()):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("DecimalToInt64(%s): %v, want VALUE_OUT_OF_RANGE", v.RatString(), err)
			}
		case err != nil || big.NewInt(got).Cmp(v.Num()) != 0:
			t.Errorf("DecimalToInt64(%s) = %d, %v", v.RatString(), got, err)
		}
		gotU, err := numeric.DecimalToUint64(d)
		switch {
		case !v.IsInt() || !inUint64(v.Num()):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("DecimalToUint64(%s): %v, want VALUE_OUT_OF_RANGE", v.RatString(), err)
			}
		case err != nil || new(big.Int).SetUint64(gotU).Cmp(v.Num()) != 0:
			t.Errorf("DecimalToUint64(%s) = %d, %v", v.RatString(), gotU, err)
		}
	}
}

func TestFloat64ToInteger(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 10))
	for _, f := range someFloat64s(r) {
		x := truncate(new(big.Rat).SetFloat64(f))
		got, err := numeric.Float64ToInt64(f)
		switch {
		case !inInt64(x):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("Float64ToInt64(%v): %v, want VALUE_OUT_OF_RANGE", f, err)
			}
		case err != nil || big.NewInt(got).Cmp(x) != 0:
			t.Errorf("Float64ToInt64(%v) = %d, %v, want %s", f, got, err, x)
		}
		gotU, err := numeric.Float64ToUint64(f)
		switch {
		case !inUint64(x):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("Float64ToUint64(%v): %v, want VALUE_OUT_OF_RANGE", f, err)
			}
		case err != nil || new(big.Int).SetUint64(gotU).Cmp(x) != 0:
			t.Errorf("Float64ToUint64(%v) = %d, %v, want %s", f, gotU, err, x)
		}
	}
}

// TestFloat64ToDecimal checks that the value of a FLOAT64 in a DECIMAL is
// the number of its text form, the shortest decimal number that reads back
// as the FLOAT64.
func TestFloat64ToDecimal(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 11))
	for _, f := range someFloat64s(r) {
		p := 1 + r.IntN(decimal.MaxDigits)
		s := r.IntN(p + 1)
		v := mustRat(t, numeric.FormatFloat64(f))
		d, err := numeric.Float64ToDecimal(f, p, s)
		switch {
		case !fits(v, p, s):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("Float64ToDecimal(%v, %d, %d): %v, want VALUE_OUT_OF_RANGE", f, p, s, err)
			}
		case err != nil || ratOfDecimal(t, d).Cmp(v) != 0:
			t.Errorf("Float64ToDecimal(%v, %d, %d): %v, want %s", f, p, s, err, v.RatString())
		}
	}
	for _, tt := range []struct {
		f    float64
		p, s int
		want string
	}{
		{0.1, 10, 2, "0.10"},
		{1.5, 2, 1, "1.5"},
		{-0.5, 1, 1, "-0.5"},
		{math.Copysign(0, -1), 1, 0, "0"},
		{1e-7, 38, 7, "0.0000001"},
		{150, 3, 0, "150"},
		{1e37, 38, 0, "1" + strings.Repeat("0", 37)},
		{9007199254740993, 16, 0, "9007199254740992"},
	} {
		d, err := numeric.Float64ToDecimal(tt.f, tt.p, tt.s)
		if err != nil || d.Format(tt.s) != tt.want {
			t.Errorf("Float64ToDecimal(%v, %d, %d) = %v, want %s", tt.f, tt.p, tt.s, err, tt.want)
		}
	}
	for _, tt := range []struct {
		f    float64
		p, s int
	}{
		{123.456, 5, 2},
		{1e38, 38, 0},
		{math.MaxFloat64, 38, 0},
		{math.SmallestNonzeroFloat64, 38, 38},
		{1e-39, 38, 38},
	} {
		if _, err := numeric.Float64ToDecimal(tt.f, tt.p, tt.s); reasonOf(err) != reasons.ValueOutOfRange {
			t.Errorf("Float64ToDecimal(%v, %d, %d): %v, want VALUE_OUT_OF_RANGE", tt.f, tt.p, tt.s, err)
		}
	}
}
