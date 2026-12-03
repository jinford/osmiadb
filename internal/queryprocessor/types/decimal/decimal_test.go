package decimal_test

import (
	"errors"
	"math/big"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/decimal"
)

// seed is the seed of the values that the tests choose, so that each run
// checks the same values.
const seed = 0x646563696d616c

// The tests compare the results with math/big.Rat, which computes the exact
// values in another way.

// sample is a text of a number, with its exact value.
type sample struct {
	text  string
	value *big.Rat
	// digits is the number of digits of the value: of the integer part
	// without the zeros at the start, and of the fraction without the zeros
	// at the end.
	digits int
}

// randomSample returns a text of a number with up to about 40 digits, with
// zeros at the start and at the end at times.
func randomSample(r *rand.Rand) sample {
	var b strings.Builder
	switch r.IntN(3) {
	case 1:
		b.WriteByte('+')
	case 2:
		b.WriteByte('-')
	}
	intPart := randomDigits(r, r.IntN(41))
	fracPart := ""
	if r.IntN(4) > 0 {
		fracPart = randomDigits(r, r.IntN(41-len(intPart)))
	}
	if r.IntN(5) == 0 {
		intPart = strings.Repeat("0", 1+r.IntN(3)) + intPart
	}
	if r.IntN(5) == 0 {
		fracPart += strings.Repeat("0", 1+r.IntN(3))
	}
	if intPart == "" && fracPart == "" {
		intPart = "0"
	}
	b.WriteString(intPart)
	if fracPart != "" || r.IntN(10) == 0 {
		b.WriteByte('.')
		b.WriteString(fracPart)
	}
	n, _ := new(big.Int).SetString("0"+intPart+fracPart, 10)
	v := new(big.Rat).SetFrac(n, pow10(len(fracPart)))
	if strings.HasPrefix(b.String(), "-") {
		v.Neg(v)
	}
	return sample{
		text:   b.String(),
		value:  v,
		digits: len(strings.TrimLeft(intPart, "0")) + len(strings.TrimRight(fracPart, "0")),
	}
}

func randomDigits(r *rand.Rand, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('0' + r.IntN(10))
	}
	return string(b)
}

func pow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

// someValues returns the samples that Parse reads, with their Decimals.
func someValues(t *testing.T, stream uint64, n int) ([]sample, []decimal.Decimal) {
	t.Helper()
	r := rand.New(rand.NewPCG(seed, stream))
	var samples []sample
	var values []decimal.Decimal
	for len(samples) < n {
		s := randomSample(r)
		if s.digits > decimal.MaxDigits {
			continue
		}
		samples = append(samples, s)
		values = append(values, mustParse(t, s.text))
	}
	return samples, values
}

func mustParse(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.Parse(s)
	if err != nil {
		t.Fatalf("Parse(%q): %v", s, err)
	}
	return d
}

// ratOf returns the value of d, read back from its text.
func ratOf(t *testing.T, d decimal.Decimal) *big.Rat {
	t.Helper()
	s := d.Format(d.Scale())
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		t.Fatalf("big.Rat does not read the text %q", s)
	}
	return r
}

// scaleOf returns the number of digits of v after the point.
func scaleOf(v *big.Rat) int {
	x := new(big.Rat).Set(v)
	for k := 0; ; k++ {
		if x.IsInt() {
			return k
		}
		x.Mul(x, big.NewRat(10, 1))
	}
}

// integerDigitsOf returns the number of digits of the integer part of v.
func integerDigitsOf(v *big.Rat) int {
	q := new(big.Int).Quo(v.Num(), v.Denom())
	if q.Sign() == 0 {
		return 0
	}
	return len(q.Abs(q).Text(10))
}

// times10 returns v times 10^n.
func times10(v *big.Rat, n int) *big.Rat {
	return new(big.Rat).Mul(v, new(big.Rat).SetInt(pow10(n)))
}

// int128 returns the signed 128-bit integer hi, lo.
func int128(hi int64, lo uint64) *big.Int {
	v := new(big.Int).Lsh(big.NewInt(hi), 64)
	return v.Add(v, new(big.Int).SetUint64(lo))
}

func reasonOf(err error) reasons.Error {
	var e *decimal.Error
	if errors.As(err, &e) {
		return e.Reason()
	}
	return reasons.Error{}
}

func TestParseReadsTheExactValue(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 1))
	for range 5000 {
		s := randomSample(r)
		d, err := decimal.Parse(s.text)
		if s.digits > decimal.MaxDigits {
			if got := reasonOf(err); got != reasons.ValueOutOfRange {
				t.Errorf("Parse(%q) with %d digits: the error %v has the reason %q, want VALUE_OUT_OF_RANGE", s.text, s.digits, err, got.Reason())
			}
			continue
		}
		if err != nil {
			t.Errorf("Parse(%q): %v", s.text, err)
			continue
		}
		if got := ratOf(t, d); got.Cmp(s.value) != 0 {
			t.Errorf("Parse(%q) = %s, want %s", s.text, got.RatString(), s.value.RatString())
		}
		if got, want := d.Scale(), scaleOf(s.value); got != want {
			t.Errorf("Parse(%q).Scale() = %d, want %d", s.text, got, want)
		}
		if got, want := d.IntegerDigits(), integerDigitsOf(s.value); got != want {
			t.Errorf("Parse(%q).IntegerDigits() = %d, want %d", s.text, got, want)
		}
	}
}

func TestParseEdges(t *testing.T) {
	nines := strings.Repeat("9", 38)
	tests := []struct {
		text  string
		scale int
		want  string
	}{
		{"0", 0, "0"},
		{"-0", 2, "0.00"},
		{"+0.000", 0, "0"},
		{"007", 0, "7"},
		{"150.000", 0, "150"},
		{"1.50", 2, "1.50"},
		{".5", 1, "0.5"},
		{"5.", 0, "5"},
		{"-.5", 3, "-0.500"},
		{"+12.25", 2, "12.25"},
		{nines, 0, nines},
		{"-" + nines, 0, "-" + nines},
		{"0." + nines, 38, "0." + nines},
		{"-0." + strings.Repeat("0", 37) + "1", 38, "-0." + strings.Repeat("0", 37) + "1"},
		{strings.Repeat("0", 50) + "1", 0, "1"},
		{"1." + strings.Repeat("0", 50), 0, "1"},
		{strings.Repeat("0", 50) + nines + "." + strings.Repeat("0", 50), 0, nines},
		{"18446744073709551616", 0, "18446744073709551616"},
		{"-9223372036854775809", 1, "-9223372036854775809.0"},
	}
	for _, tt := range tests {
		d := mustParse(t, tt.text)
		if got := d.Format(tt.scale); got != tt.want {
			t.Errorf("Parse(%q).Format(%d) = %q, want %q", tt.text, tt.scale, got, tt.want)
		}
	}
	if d := mustParse(t, "-0.00"); d != (decimal.Decimal{}) {
		t.Errorf("Parse(%q) is not the zero Decimal", "-0.00")
	}
	if a, b := mustParse(t, "1.5"), mustParse(t, "001.50000"); a != b {
		t.Errorf("Parse(%q) != Parse(%q)", "1.5", "001.50000")
	}
}

func TestParseRefusesValuesOfMoreThan38Digits(t *testing.T) {
	for _, s := range []string{
		strings.Repeat("9", 39),
		"1" + strings.Repeat("0", 38),
		"-" + strings.Repeat("9", 39),
		"0." + strings.Repeat("0", 38) + "1",
		"1." + strings.Repeat("0", 37) + "1",
		strings.Repeat("1", 20) + "." + strings.Repeat("1", 19),
	} {
		if _, err := decimal.Parse(s); reasonOf(err) != reasons.ValueOutOfRange {
			t.Errorf("Parse(%q): %v, want VALUE_OUT_OF_RANGE", s, err)
		}
	}
}

func TestParseRefusesOtherForms(t *testing.T) {
	for _, s := range []string{
		"", "+", "-", ".", "+.", "-.", "1e5", "1E5", "1.5e-3", "1.2.3", " 1", "1 ", "1,000", "1_000",
		"0x10", "NaN", "Infinity", "inf", "--1", "+-1", "1-", "1+", "١", "１", "1\x00", "'1'",
	} {
		if _, err := decimal.Parse(s); reasonOf(err) != reasons.InvalidValue {
			t.Errorf("Parse(%q): %v, want INVALID_VALUE", s, err)
		}
	}
}

// textForm matches the text of a value of DECIMAL(p, s) with s > 0. The
// test replaces S with s.
const textForm = `^-?(0|[1-9][0-9]*)\.[0-9]{S}$`

func TestFormatWritesTheScaleOfTheType(t *testing.T) {
	samples, values := someValues(t, 2, 3000)
	r := rand.New(rand.NewPCG(seed, 3))
	for i, d := range values {
		scale := d.Scale() + r.IntN(decimal.MaxDigits-d.Scale()+1)
		got := d.Format(scale)
		form := `^-?(0|[1-9][0-9]*)$`
		if scale > 0 {
			form = strings.Replace(textForm, "S", strconv.Itoa(scale), 1)
		}
		if !regexp.MustCompile(form).MatchString(got) || strings.HasPrefix(got, "-") != (samples[i].value.Sign() < 0) {
			t.Errorf("Parse(%q).Format(%d) = %q, which is not the text form of DECIMAL(38, %d)", samples[i].text, scale, got, scale)
			continue
		}
		v, _ := new(big.Rat).SetString(got)
		if v.Cmp(samples[i].value) != 0 {
			t.Errorf("Parse(%q).Format(%d) = %q, want the value %s", samples[i].text, scale, got, samples[i].value.RatString())
		}
	}
}

func TestFormatPanicsForAScaleThatDoesNotHoldTheValue(t *testing.T) {
	d := mustParse(t, "1.25")
	for _, scale := range []int{1, -1, decimal.MaxDigits + 1} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Format(%d) of 1.25 did not panic", scale)
				}
			}()
			d.Format(scale)
		}()
	}
}

func TestFitsIn(t *testing.T) {
	samples, values := someValues(t, 4, 3000)
	r := rand.New(rand.NewPCG(seed, 5))
	for i, d := range values {
		p := 1 + r.IntN(decimal.MaxDigits)
		s := r.IntN(p + 1)
		v := samples[i].value
		limit := new(big.Rat).SetInt(pow10(p - s))
		want := times10(v, s).IsInt() && new(big.Rat).Abs(v).Cmp(limit) < 0
		if got := d.FitsIn(p, s); got != want {
			t.Errorf("Parse(%q).FitsIn(%d, %d) = %t, want %t", samples[i].text, p, s, got, want)
		}
	}
	for _, tt := range []struct {
		text string
		p, s int
		want bool
	}{
		{"150.000", 12, 2, true},
		{"111.0111", 12, 2, false},
		{"9999999999.99", 12, 2, true},
		{"10000000000", 12, 2, false},
		{"0.5", 1, 1, true},
		{"0", 1, 0, true},
		{"-0.05", 2, 2, true},
		{"-0.05", 2, 1, false},
		{strings.Repeat("9", 38), 38, 0, true},
		{strings.Repeat("9", 38), 38, 1, false},
	} {
		if got := mustParse(t, tt.text).FitsIn(tt.p, tt.s); got != tt.want {
			t.Errorf("Parse(%q).FitsIn(%d, %d) = %t, want %t", tt.text, tt.p, tt.s, got, tt.want)
		}
	}
}

// roundHalfAwayFromZero returns v rounded to s digits after the point.
func roundHalfAwayFromZero(v *big.Rat, s int) *big.Rat {
	x := times10(new(big.Rat).Abs(v), s)
	q := new(big.Int).Quo(x.Num(), x.Denom())
	rest := new(big.Rat).Sub(x, new(big.Rat).SetInt(q))
	if rest.Cmp(big.NewRat(1, 2)) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	out := new(big.Rat).SetFrac(q, pow10(s))
	if v.Sign() < 0 {
		out.Neg(out)
	}
	return out
}

func TestRound(t *testing.T) {
	samples, values := someValues(t, 6, 3000)
	r := rand.New(rand.NewPCG(seed, 7))
	for i, d := range values {
		s := r.IntN(decimal.MaxDigits + 1)
		if got, want := ratOf(t, d.Round(s)), roundHalfAwayFromZero(samples[i].value, s); got.Cmp(want) != 0 {
			t.Errorf("Parse(%q).Round(%d) = %s, want %s", samples[i].text, s, got.RatString(), want.RatString())
		}
	}
	nines := strings.Repeat("9", 37)
	for _, tt := range []struct {
		text  string
		scale int
		want  string
	}{
		{"2.5", 0, "3"},
		{"-2.5", 0, "-3"},
		{"2.4999", 0, "2"},
		{"-2.4999", 0, "-2"},
		{"0.5", 0, "1"},
		{"-0.5", 0, "-1"},
		{"0.4", 0, "0"},
		{"-0.4", 0, "0"},
		{"2.45", 1, "2.5"},
		{"-2.45", 1, "-2.5"},
		{"1.005", 2, "1.01"},
		{"1.25", 3, "1.250"},
		{nines + ".5", 0, "1" + strings.Repeat("0", 37)},
		{"-" + nines + ".5", 0, "-1" + strings.Repeat("0", 37)},
		{"0." + strings.Repeat("9", 38), 0, "1"},
		{"0." + strings.Repeat("0", 37) + "5", 37, "0." + strings.Repeat("0", 36) + "1"},
	} {
		if got := ratOf(t, mustParse(t, tt.text).Round(tt.scale)); got.Cmp(mustRat(t, tt.want)) != 0 {
			t.Errorf("Parse(%q).Round(%d) = %s, want %s", tt.text, tt.scale, got.RatString(), tt.want)
		}
	}
}

func TestCompare(t *testing.T) {
	samples, values := someValues(t, 8, 400)
	// Close values: the same value with other zeros, and values that differ
	// in the last digit.
	for _, s := range []string{"1.5", "1.50", "1.49", "1.51", "-1.5", "-1.500", "0", "-0", "0.0001", "-0.0001"} {
		samples = append(samples, sample{text: s, value: mustRat(t, s)})
		values = append(values, mustParse(t, s))
	}
	for i := range values {
		for j := range values {
			want := samples[i].value.Cmp(samples[j].value)
			if got := values[i].Compare(values[j]); got != want {
				t.Errorf("Parse(%q).Compare(Parse(%q)) = %d, want %d", samples[i].text, samples[j].text, got, want)
			}
			if got := values[i] == values[j]; got != (want == 0) {
				t.Errorf("Parse(%q) == Parse(%q) is %t, want %t", samples[i].text, samples[j].text, got, want == 0)
			}
		}
	}
}

func mustRat(t *testing.T, s string) *big.Rat {
	t.Helper()
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		t.Fatalf("big.Rat does not read %q", s)
	}
	return r
}

func TestUnscaled(t *testing.T) {
	samples, values := someValues(t, 9, 3000)
	r := rand.New(rand.NewPCG(seed, 10))
	limit := new(big.Rat).SetInt(pow10(decimal.MaxDigits))
	for i, d := range values {
		s := r.IntN(decimal.MaxDigits + 1)
		x := times10(samples[i].value, s)
		want := x.IsInt() && new(big.Rat).Abs(x).Cmp(limit) < 0
		hi, lo, ok := d.Unscaled(s)
		if ok != want {
			t.Errorf("Parse(%q).Unscaled(%d) has ok %t, want %t", samples[i].text, s, ok, want)
			continue
		}
		if !ok {
			continue
		}
		if got := int128(hi, lo); got.Cmp(x.Num()) != 0 {
			t.Errorf("Parse(%q).Unscaled(%d) = %s, want %s", samples[i].text, s, got, x.Num())
		}
		if back, ok := decimal.FromUnscaled(hi, lo, s); !ok || back != d {
			t.Errorf("FromUnscaled(Parse(%q).Unscaled(%d)) = %v, %t, want the same value", samples[i].text, s, ratOf(t, back).RatString(), ok)
		}
	}
	for _, tt := range []struct {
		text  string
		scale int
		ok    bool
	}{
		{strings.Repeat("9", 38), 0, true},
		{"-" + strings.Repeat("9", 38), 0, true},
		{strings.Repeat("9", 38), 1, false},
		{"1.5", 0, false},
		{"1.5", 1, true},
		{"1.5", 38, false},
		{"0.5", 38, true},
		{"0", 38, true},
		{"0", -1, false},
		{"0", 39, false},
	} {
		if _, _, ok := mustParse(t, tt.text).Unscaled(tt.scale); ok != tt.ok {
			t.Errorf("Parse(%q).Unscaled(%d) has ok %t, want %t", tt.text, tt.scale, ok, tt.ok)
		}
	}
}

// TestUnscaledKeepsTheOrder checks that the integers of the values at one
// scale, compared as signed 128-bit integers, have the order of the values.
func TestUnscaledKeepsTheOrder(t *testing.T) {
	samples, values := someValues(t, 11, 300)
	for _, s := range []int{0, 2, 10, 20, 38} {
		for i := range values {
			hi1, lo1, ok1 := values[i].Unscaled(s)
			if !ok1 {
				continue
			}
			for j := range values {
				hi2, lo2, ok2 := values[j].Unscaled(s)
				if !ok2 {
					continue
				}
				got := compareInt128(hi1, lo1, hi2, lo2)
				if want := samples[i].value.Cmp(samples[j].value); got != want {
					t.Errorf("at the scale %d, the integers of %q and %q compare as %d, want %d", s, samples[i].text, samples[j].text, got, want)
				}
			}
		}
	}
}

// compareInt128 compares two signed 128-bit integers in the way a key
// encoding does: hi as a signed integer, then lo as an unsigned integer.
func compareInt128(hi1 int64, lo1 uint64, hi2 int64, lo2 uint64) int {
	switch {
	case hi1 < hi2:
		return -1
	case hi1 > hi2:
		return 1
	case lo1 < lo2:
		return -1
	case lo1 > lo2:
		return 1
	}
	return 0
}

func TestFromUnscaled(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 12))
	limit := pow10(decimal.MaxDigits)
	type input struct {
		hi    int64
		lo    uint64
		scale int
	}
	maxHi, maxLo := split(new(big.Int).Sub(limit, big.NewInt(1)))
	minHi, minLo := split(new(big.Int).Neg(new(big.Int).Sub(limit, big.NewInt(1))))
	outHi, outLo := split(limit)
	inputs := []input{
		{0, 0, 0}, {0, 0, 38}, {maxHi, maxLo, 0}, {minHi, minLo, 38}, {outHi, outLo, 0},
		{-1, 0, 0}, {-1 << 63, 0, 0}, {1<<63 - 1, 1<<64 - 1, 5}, {0, 1, -1}, {0, 1, 39}, {0, 100, 2},
	}
	for range 5000 {
		// Integers of up to 127 bits and a sign, most of them below 10^38.
		v := new(big.Int).Lsh(new(big.Int).SetUint64(r.Uint64()), 64)
		v.Add(v, new(big.Int).SetUint64(r.Uint64()))
		v.Rsh(v, uint(1+r.IntN(128)))
		if r.IntN(2) == 0 {
			v.Neg(v)
		}
		hi, lo := split(v)
		inputs = append(inputs, input{hi, lo, r.IntN(decimal.MaxDigits + 1)})
	}
	for _, in := range inputs {
		x := int128(in.hi, in.lo)
		want := in.scale >= 0 && in.scale <= decimal.MaxDigits && new(big.Int).Abs(x).Cmp(limit) < 0
		d, ok := decimal.FromUnscaled(in.hi, in.lo, in.scale)
		if ok != want {
			t.Errorf("FromUnscaled(%s, %d) has ok %t, want %t", x, in.scale, ok, want)
			continue
		}
		if !ok {
			continue
		}
		if got, want := ratOf(t, d), new(big.Rat).SetFrac(x, pow10(in.scale)); got.Cmp(want) != 0 {
			t.Errorf("FromUnscaled(%s, %d) = %s, want %s", x, in.scale, got.RatString(), want.RatString())
		}
	}
}

// split returns the upper and the lower 64 bits of the signed 128-bit
// integer v.
func split(v *big.Int) (int64, uint64) {
	u := new(big.Int).And(v, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1)))
	lo := new(big.Int).And(u, new(big.Int).SetUint64(1<<64-1)).Uint64()
	hi := new(big.Int).Rsh(u, 64).Uint64()
	return int64(hi), lo
}

// FuzzParse checks that Parse reads the value that big.Rat reads, and that
// the text of the value reads back as the same value.
func FuzzParse(f *testing.F) {
	for _, s := range []string{"0", "-0.00", "1.50", ".5", "5.", "+12.25", strings.Repeat("9", 38), strings.Repeat("9", 39), "1e5", "", "-", "0.0000000000000000000000000000000000000001"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		d, err := decimal.Parse(s)
		if err != nil {
			if reason := reasonOf(err); reason != reasons.InvalidValue && reason != reasons.ValueOutOfRange {
				t.Fatalf("Parse(%q): the error %v has the reason %q", s, err, reason.Reason())
			}
			return
		}
		want, ok := new(big.Rat).SetString(s)
		if !ok {
			t.Fatalf("Parse(%q) reads a text that big.Rat does not read", s)
		}
		if got := ratOf(t, d); got.Cmp(want) != 0 {
			t.Fatalf("Parse(%q) = %s, want %s", s, got.RatString(), want.RatString())
		}
		if back := mustParse(t, d.Format(d.Scale())); back != d {
			t.Fatalf("the text of Parse(%q) reads back as another value", s)
		}
	})
}
