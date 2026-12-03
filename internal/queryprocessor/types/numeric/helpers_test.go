package numeric_test

import (
	"errors"
	"math"
	"math/big"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/decimal"
)

// seed is the seed of the values that the tests choose, so that each run
// checks the same values.
const seed = 0x6e756d65726963

// The tests compare the results with math/big.Rat, which computes the exact
// values in another way.

// reasonOf returns the reason of a failure of this package or of package
// decimal, or the zero reasons.Error when err has none.
func reasonOf(err error) reasons.Error {
	var r interface{ Reason() reasons.Error }
	if errors.As(err, &r) {
		return r.Reason()
	}
	return reasons.Error{}
}

func pow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

// ratOfDecimal returns the value of d, read back from its text.
func ratOfDecimal(t *testing.T, d decimal.Decimal) *big.Rat {
	t.Helper()
	return mustRat(t, d.Format(d.Scale()))
}

func mustRat(t *testing.T, s string) *big.Rat {
	t.Helper()
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		t.Fatalf("big.Rat does not read %q", s)
	}
	return r
}

func mustDecimal(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.Parse(s)
	if err != nil {
		t.Fatalf("decimal.Parse(%q): %v", s, err)
	}
	return d
}

// fits reports whether DECIMAL(p, s) holds v.
func fits(v *big.Rat, p, s int) bool {
	scaled := new(big.Rat).Mul(v, new(big.Rat).SetInt(pow10(s)))
	return scaled.IsInt() && new(big.Rat).Abs(v).Cmp(new(big.Rat).SetInt(pow10(p-s))) < 0
}

// nearestFloat64 returns the FLOAT64 nearest to v, and whether v is beyond
// the largest FLOAT64.
func nearestFloat64(v *big.Rat) (float64, bool) {
	f, _ := v.Float64()
	if f == 0 {
		f = 0
	}
	return f, math.IsInf(f, 0)
}

// truncate returns the integer next to v on the side of 0.
func truncate(v *big.Rat) *big.Int {
	return new(big.Int).Quo(v.Num(), v.Denom())
}

var (
	minInt64  = big.NewInt(-1 << 63)
	maxInt64  = big.NewInt(1<<63 - 1)
	maxUint64 = new(big.Int).SetUint64(1<<64 - 1)
)

// inInt64 and inUint64 report whether INT64 and UINT64 hold the integer x.
func inInt64(x *big.Int) bool  { return x.Cmp(minInt64) >= 0 && x.Cmp(maxInt64) <= 0 }
func inUint64(x *big.Int) bool { return x.Sign() >= 0 && x.Cmp(maxUint64) <= 0 }
