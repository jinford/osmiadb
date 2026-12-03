package numeric_test

import (
	"math"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/decimal"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/numeric"
)

func mustNumber(t *testing.T, s string) numeric.Number {
	t.Helper()
	n, err := numeric.ParseNumber(s)
	if err != nil {
		t.Fatalf("ParseNumber(%q): %v", s, err)
	}
	return n
}

func TestParseNumberRefusesOtherForms(t *testing.T) {
	for _, s := range []string{
		"", "+", "-", ".", "+.", "e5", ".e5", "1e", "1e+", "E-", "1e5.5", "1.2.3", " 1", "1 ", "1_000", "1,000",
		"0x10", "NaN", "Infinity", "1f", "١", "１", "--1", "1e--5", "1e5e5", "'1'",
	} {
		if _, err := numeric.ParseNumber(s); reasonOf(err) != reasons.InvalidValue {
			t.Errorf("ParseNumber(%q): %v, want INVALID_VALUE", s, err)
		}
	}
}

// Digits counts the digits of the integer part without the zeros at the
// start, and the digits after the point without the zeros at the end, as
// the smallest DECIMAL that holds the number has them.
func TestNumberDigits(t *testing.T) {
	for _, c := range []struct {
		s              string
		integer, scale int64
	}{
		{"0", 0, 0}, {"-0.000", 0, 0}, {"007.50", 1, 1}, {"12.34", 2, 2}, {"1e2", 3, 0}, {"1.5e-3", 0, 4}, {".5", 0, 1}, {"5.", 1, 0},
	} {
		n := mustNumber(t, c.s)
		if i, s := n.Digits(); i != c.integer || s != c.scale {
			t.Errorf("Digits of %s = %d, %d, want %d, %d", c.s, i, s, c.integer, c.scale)
		}
		p := max(c.integer+c.scale, 1)
		if _, err := n.Decimal(int(p), int(c.scale)); err != nil {
			t.Errorf("%s does not fit DECIMAL(%d, %d): %v", c.s, p, c.scale, err)
		}
	}
}

// TestNumberConversions converts numbers to each numeric type, and compares
// the results with the exact values.
func TestNumberConversions(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 4))
	for range 5000 {
		s, v := randomNumber(r, 45)
		n := mustNumber(t, s)

		i, err := n.Int64()
		switch {
		case !v.IsInt() || !inInt64(v.Num()):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("ParseNumber(%q).Int64(): %v, want VALUE_OUT_OF_RANGE", s, err)
			}
		case err != nil || big.NewInt(i).Cmp(v.Num()) != 0:
			t.Errorf("ParseNumber(%q).Int64() = %d, %v, want %s", s, i, err, v.RatString())
		}

		u, err := n.Uint64()
		switch {
		case !v.IsInt() || !inUint64(v.Num()):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("ParseNumber(%q).Uint64(): %v, want VALUE_OUT_OF_RANGE", s, err)
			}
		case err != nil || new(big.Int).SetUint64(u).Cmp(v.Num()) != 0:
			t.Errorf("ParseNumber(%q).Uint64() = %d, %v, want %s", s, u, err, v.RatString())
		}

		p := 1 + r.IntN(decimal.MaxDigits)
		sc := r.IntN(p + 1)
		d, err := n.Decimal(p, sc)
		switch {
		case !fits(v, p, sc):
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("ParseNumber(%q).Decimal(%d, %d): %v, want VALUE_OUT_OF_RANGE", s, p, sc, err)
			}
		case err != nil || ratOfDecimal(t, d).Cmp(v) != 0:
			t.Errorf("ParseNumber(%q).Decimal(%d, %d) = %v, want %s", s, p, sc, err, v.RatString())
		}

		f, err := n.Float64()
		want, _ := nearestFloat64(v)
		if err != nil || math.Float64bits(f) != math.Float64bits(want) {
			t.Errorf("ParseNumber(%q).Float64() = %v, %v, want %v", s, f, err, want)
		}

		f, err = n.ExactFloat64()
		switch {
		case new(big.Rat).SetFloat64(want).Cmp(v) != 0:
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("ParseNumber(%q).ExactFloat64(): %v, want VALUE_OUT_OF_RANGE", s, err)
			}
		case err != nil || f != want:
			t.Errorf("ParseNumber(%q).ExactFloat64() = %v, %v, want %v", s, f, err, want)
		}
	}
}

// TestNumberEdges checks the numbers of the literal rules and the edges of
// the ranges.
func TestNumberEdges(t *testing.T) {
	type result struct {
		value  string
		reason reasons.Error
	}
	ok := func(v string) result { return result{value: v} }
	outOfRange := result{reason: reasons.ValueOutOfRange}
	asInt64 := func(n numeric.Number) result {
		i, err := n.Int64()
		if err != nil {
			return result{reason: reasonOf(err)}
		}
		return result{value: numeric.FormatInt64(i)}
	}
	asUint64 := func(n numeric.Number) result {
		u, err := n.Uint64()
		if err != nil {
			return result{reason: reasonOf(err)}
		}
		return result{value: numeric.FormatUint64(u)}
	}
	asDecimal := func(p, s int) func(numeric.Number) result {
		return func(n numeric.Number) result {
			d, err := n.Decimal(p, s)
			if err != nil {
				return result{reason: reasonOf(err)}
			}
			return result{value: d.Format(s)}
		}
	}
	asExactFloat64 := func(n numeric.Number) result {
		f, err := n.ExactFloat64()
		if err != nil {
			return result{reason: reasonOf(err)}
		}
		return result{value: numeric.FormatFloat64(f)}
	}
	for _, tt := range []struct {
		text    string
		convert func(numeric.Number) result
		want    result
	}{
		{"42", asUint64, ok("42")},
		{"-1", asUint64, outOfRange},
		{"-0", asUint64, ok("0")},
		{"-0.0e7", asUint64, ok("0")},
		{"1.5", asInt64, outOfRange},
		{"1.0", asInt64, ok("1")},
		{"1e2", asInt64, ok("100")},
		{"1.5e1", asInt64, ok("15")},
		{"100e-2", asInt64, ok("1")},
		{"9223372036854775807", asInt64, ok("9223372036854775807")},
		{"9223372036854775808", asInt64, outOfRange},
		{"-9223372036854775808", asInt64, ok("-9223372036854775808")},
		{"-9.223372036854775808e18", asInt64, ok("-9223372036854775808")},
		{"-9223372036854775809", asInt64, outOfRange},
		{"18446744073709551615", asUint64, ok("18446744073709551615")},
		{"1.8446744073709551615e19", asUint64, ok("18446744073709551615")},
		{"18446744073709551616", asUint64, outOfRange},
		{"1e19", asUint64, ok("10000000000000000000")},
		{"1e20", asUint64, outOfRange},
		{"1e99999999999999999999", asInt64, outOfRange},
		{"1e-99999999999999999999", asInt64, outOfRange},
		{"0", asDecimal(12, 2), ok("0.00")},
		{"100", asDecimal(12, 2), ok("100.00")},
		{"1.234", asDecimal(12, 2), outOfRange},
		{"1.230", asDecimal(12, 2), ok("1.23")},
		{"1.5e2", asDecimal(12, 2), ok("150.00")},
		{"150.000", asDecimal(12, 2), ok("150.00")},
		{"111.0111", asDecimal(12, 2), outOfRange},
		{"9999999999.99", asDecimal(12, 2), ok("9999999999.99")},
		{"10000000000", asDecimal(12, 2), outOfRange},
		{strings.Repeat("9", 38), asDecimal(38, 0), ok(strings.Repeat("9", 38))},
		{"1e38", asDecimal(38, 0), outOfRange},
		{"12345678901234567890123456789012345678e-38", asDecimal(38, 38), ok("0.12345678901234567890123456789012345678")},
		{"1e-38", asDecimal(38, 38), ok("0." + strings.Repeat("0", 37) + "1")},
		{"1e-39", asDecimal(38, 38), outOfRange},
		{"1.5", asExactFloat64, ok("1.5")},
		{"0.1", asExactFloat64, outOfRange},
		{"9007199254740992", asExactFloat64, ok("9007199254740992")},
		{"9007199254740993", asExactFloat64, outOfRange},
		{"1.7976931348623157e308", asExactFloat64, outOfRange},
		{"179769313486231570814527423731704356798070567525844996598917476803157260780028538760589558632766878171540458953514382464234321326889464182768467546703537516986049910576551282076245490090389328944075868508455133942304583236903222948165808559332123348274797826204144723168738177180919299881250404026184124858368", asExactFloat64, ok("1.7976931348623157e+308")},
		{"4.9406564584124654e-324", asExactFloat64, outOfRange},
		{"1e-400", asExactFloat64, outOfRange},
		{"1e400", asExactFloat64, outOfRange},
		{"-0.0", asExactFloat64, ok("0")},
	} {
		if got := tt.convert(mustNumber(t, tt.text)); got != tt.want {
			t.Errorf("the number %q converts to %q with the reason %q, want %q with the reason %q", tt.text, got.value, got.reason.Reason(), tt.want.value, tt.want.reason.Reason())
		}
	}
}
