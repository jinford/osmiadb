package numeric_test

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"math/big"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/numeric"
)

// readLines returns the fields of each line of the file testdata/name.
func readLines(t *testing.T, name string) [][]string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var lines [][]string
	for line := range strings.Lines(string(b)) {
		lines = append(lines, strings.Fields(line))
	}
	return lines
}

func parseBits(t *testing.T, s string) float64 {
	t.Helper()
	b, err := strconv.ParseUint(s, 16, 64)
	if err != nil {
		t.Fatalf("the bits %q: %v", s, err)
	}
	return math.Float64frombits(b)
}

// TestFormatFloat64RFC8785Samples checks the samples of RFC 8785.
func TestFormatFloat64RFC8785Samples(t *testing.T) {
	lines := readLines(t, "rfc8785-samples.txt")
	if len(lines) == 0 {
		t.Fatal("rfc8785-samples.txt has no line")
	}
	for _, line := range lines {
		f := parseBits(t, line[0])
		if len(line) == 1 {
			// JSON has no such number, and FLOAT64 has no such value.
			if _, err := numeric.Float64(f); reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("Float64 of the bits %s: %v, want VALUE_OUT_OF_RANGE", line[0], err)
			}
			continue
		}
		if got := numeric.FormatFloat64(f); got != line[1] {
			t.Errorf("FormatFloat64 of the bits %s = %q, want %q", line[0], got, line[1])
		}
	}
}

// es6Numbers returns a function that returns the doubles of the ES6 number
// test set in order. testdata/README.md says how the test set makes them.
func es6Numbers(t *testing.T) func() float64 {
	var static []float64
	for _, line := range readLines(t, "es6-static.txt") {
		static = append(static, parseBits(t, line[0]))
	}
	const serial = 2000
	i := 0
	var block [sha256.Size]byte
	var rest []byte
	return func() float64 {
		defer func() { i++ }()
		switch {
		case i < len(static):
			return static[i]
		case i < len(static)+serial:
			return math.Float64frombits(0x0010000000000000 + uint64(i-len(static)))
		}
		for {
			if len(rest) == 0 {
				block = sha256.Sum256(block[:])
				rest = block[:]
			}
			f := math.Float64frombits(binary.LittleEndian.Uint64(rest))
			rest = rest[8:]
			if f != 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return f
			}
		}
	}
}

// es6Lines is the number of lines of the ES6 number test set that the test
// writes.
const es6Lines = 100000

// TestFormatFloat64ES6Numbers writes the lines of the ES6 number test set
// with FormatFloat64, and compares their SHA-256 hashes with the published
// hashes. It also reads each text back with ParseFloat64.
func TestFormatFloat64ES6Numbers(t *testing.T) {
	want := map[int]string{}
	for _, line := range readLines(t, "es6-sha256.txt") {
		n, err := strconv.Atoi(line[1])
		if err != nil {
			t.Fatal(err)
		}
		if n <= es6Lines {
			want[n] = line[0]
		}
	}
	if len(want) == 0 {
		t.Fatalf("es6-sha256.txt has no hash of %d lines or fewer", es6Lines)
	}
	next := es6Numbers(t)
	h := sha256.New()
	var line []byte
	for n := 1; n <= es6Lines; n++ {
		f := next()
		text := numeric.FormatFloat64(f)
		line = strconv.AppendUint(line[:0], math.Float64bits(f), 16)
		line = append(line, ',')
		line = append(line, text...)
		line = append(line, '\n')
		h.Write(line)
		if sum, ok := want[n]; ok {
			if got := hex.EncodeToString(h.Sum(nil)); got != sum {
				t.Errorf("the SHA-256 hash of the first %d lines is %s, want %s", n, got, sum)
			}
		}
		back, err := numeric.ParseFloat64(text)
		if f == 0 {
			// The test set has -0.0, and FLOAT64 has 0.0 in its place.
			f = 0
		}
		if err != nil || math.Float64bits(back) != math.Float64bits(f) {
			t.Errorf("ParseFloat64(%q) = %v, %v, want the bits %x", text, back, err, math.Float64bits(f))
		}
	}
}

func TestFormatFloat64PanicsForNaNAndInfinities(t *testing.T) {
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("FormatFloat64(%v) did not panic", f)
				}
			}()
			numeric.FormatFloat64(f)
		}()
	}
}

// randomNumber returns a text of a number in decimal, with up to 30 digits,
// and its value. At times the text has an exponent from -maxExp to maxExp,
// and it has none when maxExp is 0.
func randomNumber(r *rand.Rand, maxExp int) (string, *big.Rat) {
	var b strings.Builder
	switch r.IntN(3) {
	case 1:
		b.WriteByte('+')
	case 2:
		b.WriteByte('-')
	}
	digits := make([]byte, 1+r.IntN(30))
	for i := range digits {
		digits[i] = byte('0' + r.IntN(10))
	}
	point := r.IntN(len(digits) + 1)
	b.Write(digits[:point])
	if point < len(digits) || r.IntN(5) == 0 {
		b.WriteByte('.')
	}
	b.Write(digits[point:])
	exp := 0
	if maxExp > 0 && r.IntN(3) > 0 {
		exp = r.IntN(2*maxExp+1) - maxExp
		b.WriteByte("eE"[r.IntN(2)])
		switch {
		case exp < 0:
			b.WriteByte('-')
		case r.IntN(2) == 0:
			b.WriteByte('+')
		}
		b.WriteString(strconv.Itoa(max(exp, -exp)))
	}
	// The number is the digits times 10^(exp - the digits after the point).
	v := new(big.Rat)
	n, _ := new(big.Int).SetString(string(digits), 10)
	shift := exp - (len(digits) - point)
	if shift >= 0 {
		v.SetInt(n.Mul(n, pow10(shift)))
	} else {
		v.SetFrac(n, pow10(-shift))
	}
	if strings.HasPrefix(b.String(), "-") {
		v.Neg(v)
	}
	return b.String(), v
}

// TestParseFloat64TakesTheNearestValue compares ParseFloat64 with the
// nearest FLOAT64 that big.Rat computes, which takes the even one of two
// nearest values.
func TestParseFloat64TakesTheNearestValue(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 3))
	for range 5000 {
		s, v := randomNumber(r, 340)
		got, err := numeric.ParseFloat64(s)
		want, beyond := nearestFloat64(v)
		if beyond {
			if reasonOf(err) != reasons.ValueOutOfRange {
				t.Errorf("ParseFloat64(%q): %v, want VALUE_OUT_OF_RANGE", s, err)
			}
			continue
		}
		if err != nil || math.Float64bits(got) != math.Float64bits(want) {
			t.Errorf("ParseFloat64(%q) = %v, %v, want %v", s, got, err, want)
		}
	}
	// Halfway between two FLOAT64 values: the even one.
	for _, x := range []uint64{1 << 53, 1<<53 + 2, 1<<60 + 1<<8, 1<<63 - 1<<10} {
		// x is a FLOAT64, and x + ulp/2 is halfway to the next FLOAT64.
		half := new(big.Rat).SetFrac(new(big.Int).SetUint64(2*x+ulp(x)), big.NewInt(2))
		s := half.FloatString(1)
		got, err := numeric.ParseFloat64(s)
		want, _ := nearestFloat64(half)
		if err != nil || got != want {
			t.Errorf("ParseFloat64(%q) = %v, %v, want %v", s, got, err, want)
		}
	}
}

// ulp returns the distance from the FLOAT64 x to the next FLOAT64 above it.
func ulp(x uint64) uint64 {
	f := float64(x)
	return uint64(math.Nextafter(f, math.Inf(1)) - f)
}
