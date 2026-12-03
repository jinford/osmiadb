package decimal

import (
	"cmp"
	"math/bits"
	"strconv"
)

// uint128 is an unsigned 128-bit integer.
type uint128 struct{ hi, lo uint64 }

// pow10 holds 10^n at the index n, for n from 0 to MaxDigits.
var pow10 = func() (p [MaxDigits + 1]uint128) {
	p[0] = uint128{lo: 1}
	for n := 1; n <= MaxDigits; n++ {
		p[n], _ = p[n-1].mul64(10)
	}
	return p
}()

// pow10Max64 is the largest n with 10^n less than 2^64.
const pow10Max64 = 19

func (a uint128) isZero() bool { return a.hi == 0 && a.lo == 0 }

func (a uint128) cmp(b uint128) int {
	if c := cmp.Compare(a.hi, b.hi); c != 0 {
		return c
	}
	return cmp.Compare(a.lo, b.lo)
}

// mul64 returns a*m, and whether the product overflows 128 bits.
func (a uint128) mul64(m uint64) (uint128, bool) {
	hh, hl := bits.Mul64(a.hi, m)
	lh, ll := bits.Mul64(a.lo, m)
	hi, carry := bits.Add64(hl, lh, 0)
	return uint128{hi, ll}, hh != 0 || carry != 0
}

// add64 returns a+x. The sum does not overflow 128 bits for the values of
// this package.
func (a uint128) add64(x uint64) uint128 {
	lo, carry := bits.Add64(a.lo, x, 0)
	return uint128{a.hi + carry, lo}
}

// divmod64 returns a/d and a%d. d is not 0.
func (a uint128) divmod64(d uint64) (uint128, uint64) {
	qhi, r := bits.Div64(0, a.hi, d)
	qlo, r := bits.Div64(r, a.lo, d)
	return uint128{qhi, qlo}, r
}

// negate returns the two's complement of a: 2^128 - a.
func (a uint128) negate() uint128 {
	lo, borrow := bits.Sub64(0, a.lo, 0)
	hi, _ := bits.Sub64(0, a.hi, borrow)
	return uint128{hi, lo}
}

// mulPow10 returns a*10^n, and whether the product overflows 128 bits.
func mulPow10(a uint128, n int) (uint128, bool) {
	for n > 0 {
		k := min(n, pow10Max64)
		var overflow bool
		if a, overflow = a.mul64(pow10[k].lo); overflow {
			return uint128{}, true
		}
		n -= k
	}
	return a, false
}

// divPow10 returns a/10^n and a%10^n, for n from 0 to MaxDigits.
func divPow10(a uint128, n int) (q, r uint128) {
	if n <= pow10Max64 {
		q, r64 := a.divmod64(pow10[n].lo)
		return q, uint128{lo: r64}
	}
	q1, r1 := a.divmod64(pow10[pow10Max64].lo)
	q, r2 := q1.divmod64(pow10[n-pow10Max64].lo)
	// r2 is less than 10^(n-19), so r2*10^19 + r1 is less than 10^n.
	r, _ = uint128{lo: r2}.mul64(pow10[pow10Max64].lo)
	return q, r.add64(r1)
}

// numDigits returns the number of decimal digits of a, or 0 when a is 0. a
// is less than 10^38.
func numDigits(a uint128) int {
	n := 0
	for n < MaxDigits && a.cmp(pow10[n]) >= 0 {
		n++
	}
	return n
}

// appendDigits appends the decimal digits of a to b. a is less than 10^38.
func appendDigits(b []byte, a uint128) []byte {
	if a.hi == 0 {
		return strconv.AppendUint(b, a.lo, 10)
	}
	// a/10^19 is less than 10^19, so it fits in 64 bits, and it is not 0.
	q, r := a.divmod64(pow10[pow10Max64].lo)
	b = strconv.AppendUint(b, q.lo, 10)
	var low [pow10Max64]byte
	for i := len(low) - 1; i >= 0; i-- {
		low[i] = byte('0' + r%10)
		r /= 10
	}
	return append(b, low[:]...)
}
