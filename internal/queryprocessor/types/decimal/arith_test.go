package decimal_test

import (
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/types/decimal"
)

// The tests of the arithmetic compare each result with the exact value that
// math/big.Rat computes, and with the rule of the operation: the digits of a
// Decimal, and the rounding of Div and RoundHalfEven.

// arithSample returns a text of a number of at most 38 digits. Most of them
// have few digits, so that many sums, products, and quotients fit in 38
// digits, and some are near each limit.
func arithSample(r *rand.Rand) string {
	digits := r.IntN(r.IntN(decimal.MaxDigits+1) + 1)
	if r.IntN(8) == 0 {
		digits = decimal.MaxDigits - r.IntN(3)
	}
	scale := r.IntN(digits + 1)
	if r.IntN(8) == 0 {
		// A number less than 1 with zeros after the point.
		scale = digits + r.IntN(decimal.MaxDigits-digits+1)
	}
	d := []byte(randomDigits(r, digits))
	if len(d) > 0 && r.IntN(4) == 0 {
		// Nines, which carry in a sum and round up.
		for i := range d {
			d[i] = '9'
		}
	}
	s := strings.Repeat("0", max(scale-len(d), 0)+1) + string(d)
	point := len(s) - scale
	text := s[:point] + "." + s[point:]
	if r.IntN(2) == 0 {
		text = "-" + text
	}
	return text
}

// digitsOf returns the number of digits of v: of its integer part without
// the zeros at the start, and of its fraction without the zeros at the end.
func digitsOf(v *big.Rat) int { return integerDigitsOf(v) + scaleOf(v) }

// exact returns the Decimal of v, and whether a Decimal holds v: whether v
// has a finite number of digits after the point, and 38 digits or less.
func exact(t *testing.T, v *big.Rat) (*big.Rat, bool) {
	t.Helper()
	x := new(big.Rat).Set(v)
	for range decimal.MaxDigits + 1 {
		if x.IsInt() {
			return v, digitsOf(v) <= decimal.MaxDigits
		}
		x.Mul(x, big.NewRat(10, 1))
	}
	return nil, false
}

// checkResult fails the test when the result got, ok of the operation what
// is not want: the value want when a Decimal holds it, and ok false when
// wantOK is false.
func checkResult(t *testing.T, what string, got decimal.Decimal, ok bool, want *big.Rat, wantOK bool) {
	t.Helper()
	switch {
	case ok != wantOK:
		t.Errorf("%s has ok %t, want %t", what, ok, wantOK)
	case ok && ratOf(t, got).Cmp(want) != 0:
		t.Errorf("%s = %s, want %s", what, ratOf(t, got).RatString(), want.RatString())
	}
}

// roundHalfEven returns v rounded to s digits after the point, with a value
// halfway between two such numbers rounded to the even one.
func roundHalfEven(v *big.Rat, s int) *big.Rat {
	x := times10(new(big.Rat).Abs(v), s)
	q := new(big.Int).Quo(x.Num(), x.Denom())
	rest := new(big.Rat).Sub(x, new(big.Rat).SetInt(q))
	if c := rest.Cmp(big.NewRat(1, 2)); c > 0 || c == 0 && q.Bit(0) == 1 {
		q.Add(q, big.NewInt(1))
	}
	out := new(big.Rat).SetFrac(q, pow10(s))
	if v.Sign() < 0 {
		out.Neg(out)
	}
	return out
}

// fitsIn reports whether DECIMAL(38, s) holds v, which has s digits after
// the point or less.
func fitsIn(v *big.Rat, s int) bool {
	return new(big.Rat).Abs(times10(v, s)).Cmp(new(big.Rat).SetInt(pow10(decimal.MaxDigits))) < 0
}

// TestArithmeticAgreesWithMathBig checks Add, Sub, Mul, Div, RoundHalfEven,
// Neg, Abs, and Sign on generated values against math/big.Rat.
func TestArithmeticAgreesWithMathBig(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 20))
	for range 20000 {
		at, bt := arithSample(r), arithSample(r)
		a, b := mustParse(t, at), mustParse(t, bt)
		av, bv := mustRat(t, at), mustRat(t, bt)

		sum, ok := a.Add(b)
		want, wantOK := exact(t, new(big.Rat).Add(av, bv))
		checkResult(t, at+" + "+bt, sum, ok, want, wantOK)
		diff, ok := a.Sub(b)
		want, wantOK = exact(t, new(big.Rat).Sub(av, bv))
		checkResult(t, at+" - "+bt, diff, ok, want, wantOK)
		product, ok := a.Mul(b)
		want, wantOK = exact(t, new(big.Rat).Mul(av, bv))
		checkResult(t, at+" * "+bt, product, ok, want, wantOK)

		s := r.IntN(decimal.MaxDigits + 1)
		if b.Sign() != 0 {
			q, ok := a.Div(b, s)
			want := roundHalfAwayFromZero(new(big.Rat).Quo(av, bv), s)
			checkResult(t, at+" / "+bt+" at the scale "+itoa(s), q, ok, want, fitsIn(want, s))
		}
		if got, want := ratOf(t, a.RoundHalfEven(s)), roundHalfEven(av, s); got.Cmp(want) != 0 {
			t.Errorf("Parse(%q).RoundHalfEven(%d) = %s, want %s", at, s, got.RatString(), want.RatString())
		}
		if got, want := ratOf(t, a.Neg()), new(big.Rat).Neg(av); got.Cmp(want) != 0 {
			t.Errorf("Parse(%q).Neg() = %s, want %s", at, got.RatString(), want.RatString())
		}
		if got, want := ratOf(t, a.Abs()), new(big.Rat).Abs(av); got.Cmp(want) != 0 {
			t.Errorf("Parse(%q).Abs() = %s, want %s", at, got.RatString(), want.RatString())
		}
		if got, want := a.Sign(), av.Sign(); got != want {
			t.Errorf("Parse(%q).Sign() = %d, want %d", at, got, want)
		}
	}
}

func itoa(n int) string { return big.NewInt(int64(n)).String() }

// The edges of the arithmetic: the largest values, carries into the 39th
// digit, products whose digits after the point go past 38, and quotients
// exactly halfway, with each sign.
func TestArithmeticAtTheEdges(t *testing.T) {
	nines := strings.Repeat("9", 38)
	tiny := "0." + strings.Repeat("0", 37) + "1"
	ops := map[string]func(a, b decimal.Decimal) (decimal.Decimal, bool){
		"+": decimal.Decimal.Add,
		"-": decimal.Decimal.Sub,
		"*": decimal.Decimal.Mul,
	}
	for _, tt := range []struct {
		a, op, b string
		want     string
	}{
		{nines, "+", "0", nines},
		{nines, "+", "1", ""},
		{"-" + nines, "-", "1", ""},
		{"-" + nines, "+", "1", "-" + strings.Repeat("9", 37) + "8"},
		{nines, "-", nines, "0"},
		{nines, "+", "0.5", ""},
		{strings.Repeat("9", 37), "+", "0.5", strings.Repeat("9", 37) + ".5"},
		{strings.Repeat("9", 36), "+", "0.5", strings.Repeat("9", 36) + ".5"},
		{"0.5", "+", "0.5", "1"},
		{tiny, "+", tiny, "0." + strings.Repeat("0", 37) + "2"},
		{tiny, "-", tiny, "0"},
		{"1", "-", tiny, "0." + strings.Repeat("9", 38)},
		{"10", "-", tiny, ""},
		{tiny, "*", tiny, ""},
		{tiny, "*", "10", "0." + strings.Repeat("0", 36) + "1"},
		{"0.1", "*", "10", "1"},
		{"0.5", "*", "2" + strings.Repeat("0", 37), "1" + strings.Repeat("0", 37)},
		{"5", "*", "2" + strings.Repeat("0", 37), ""},
		{nines, "*", "1", nines},
		{nines, "*", "-1", "-" + nines},
		{nines, "*", nines, ""},
		{"-1.5", "*", "-1.5", "2.25"},
		{"1" + strings.Repeat("0", 19), "*", "1" + strings.Repeat("0", 18), "1" + strings.Repeat("0", 37)},
		{"1" + strings.Repeat("0", 19), "*", "1" + strings.Repeat("0", 19), ""},
	} {
		got, ok := ops[tt.op](mustParse(t, tt.a), mustParse(t, tt.b))
		what := tt.a + " " + tt.op + " " + tt.b
		if tt.want == "" {
			if ok {
				t.Errorf("%s = %s, want no Decimal", what, ratOf(t, got).RatString())
			}
			continue
		}
		checkResult(t, what, got, ok, mustRat(t, tt.want), true)
	}
	for _, tt := range []struct {
		a, b  string
		scale int
		want  string
	}{
		{"1", "3", 9, "0.333333333"},
		{"2", "3", 9, "0.666666667"},
		{"-2", "3", 9, "-0.666666667"},
		{"2", "-3", 0, "-1"},
		{"1", "8", 2, "0.13"},
		{"-1", "8", 2, "-0.13"},
		{"5", "2", 0, "3"},
		{"-5", "2", 0, "-3"},
		{"-5", "-2", 0, "3"},
		{"1", "3", 38, "0." + strings.Repeat("3", 38)},
		{"2", "3", 38, "0." + strings.Repeat("6", 37) + "7"},
		{"1", "4", 0, "0"},
		{"1", "2", 0, "1"},
		{"-1", "2", 0, "-1"},
		{nines, "1", 0, nines},
		{nines, "-1", 0, "-" + nines},
		{nines, "10", 0, "1" + strings.Repeat("0", 37)},
		{nines, "0.1", 0, ""},
		{nines, "1", 1, ""},
		{"1", tiny, 0, ""},
		{"0.01", tiny, 0, "1" + strings.Repeat("0", 36)},
		{tiny, nines, 38, "0"},
		{tiny, "2", 38, "0." + strings.Repeat("0", 37) + "1"},
		{tiny, "3", 38, "0"},
		{"12.5", "0.1", 2, "125"},
		{"0." + strings.Repeat("1", 38), "0." + strings.Repeat("0", 36) + "11", 38, ""},
		{"0." + strings.Repeat("1", 38), "0." + strings.Repeat("0", 36) + "11", 0, "1" + strings.Repeat("01", 18)},
	} {
		got, ok := mustParse(t, tt.a).Div(mustParse(t, tt.b), tt.scale)
		what := tt.a + " / " + tt.b + " at the scale " + itoa(tt.scale)
		if tt.want == "" {
			if ok {
				t.Errorf("%s = %s, want no Decimal", what, ratOf(t, got).RatString())
			}
			continue
		}
		checkResult(t, what, got, ok, mustRat(t, tt.want), true)
	}
	for _, tt := range []struct {
		text  string
		scale int
		want  string
	}{
		{"2.5", 0, "2"},
		{"3.5", 0, "4"},
		{"-2.5", 0, "-2"},
		{"-3.5", 0, "-4"},
		{"2.51", 0, "3"},
		{"2.4999", 0, "2"},
		{"0.5", 0, "0"},
		{"1.5", 0, "2"},
		{"0.125", 2, "0.12"},
		{"0.135", 2, "0.14"},
		{"1.25", 3, "1.25"},
		{strings.Repeat("9", 37) + ".5", 0, "1" + strings.Repeat("0", 37)},
		{"0." + strings.Repeat("0", 37) + "5", 37, "0"},
	} {
		if got := ratOf(t, mustParse(t, tt.text).RoundHalfEven(tt.scale)); got.Cmp(mustRat(t, tt.want)) != 0 {
			t.Errorf("Parse(%q).RoundHalfEven(%d) = %s, want %s", tt.text, tt.scale, got.RatString(), tt.want)
		}
	}
	if d := mustParse(t, "0").Neg(); d != (decimal.Decimal{}) {
		t.Errorf("the negative of 0 is not the zero Decimal")
	}
}

// Div panics for a divisor of 0 and for a scale out of the range, and
// RoundHalfEven for a scale less than 0: no DECIMAL has that scale.
func TestDivAndRoundHalfEvenPanicForTheirOutOfRangeArguments(t *testing.T) {
	one := mustParse(t, "1")
	for what, call := range map[string]func(){
		"Div by 0":                      func() { one.Div(decimal.Decimal{}, 2) },
		"Div at the scale -1":           func() { one.Div(one, -1) },
		"Div at the scale 39":           func() { one.Div(one, decimal.MaxDigits+1) },
		"RoundHalfEven to the scale -1": func() { one.RoundHalfEven(-1) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s did not panic", what)
				}
			}()
			call()
		}()
	}
}
