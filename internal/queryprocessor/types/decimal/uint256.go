package decimal

import "math/bits"

// uint256 is an unsigned 256-bit integer, in four words of 64 bits from the
// lowest. It holds the intermediate results of the arithmetic: a product of
// two coefficients is less than 10^76, which is less than 2^256.
type uint256 [4]uint64

// wide returns a as a uint256.
func wide(a uint128) uint256 { return uint256{a.lo, a.hi} }

// narrow returns a as a uint128, and whether a is less than 2^128.
func (a uint256) narrow() (uint128, bool) {
	return uint128{hi: a[1], lo: a[0]}, a[2] == 0 && a[3] == 0
}

func (a uint256) isZero() bool { return a == uint256{} }

func (a uint256) cmp(b uint256) int {
	for i := len(a) - 1; i >= 0; i-- {
		switch {
		case a[i] < b[i]:
			return -1
		case a[i] > b[i]:
			return 1
		}
	}
	return 0
}

// words returns the number of words of a up to its highest word that is not
// 0: 0 for 0.
func (a uint256) words() int {
	n := len(a)
	for n > 0 && a[n-1] == 0 {
		n--
	}
	return n
}

// add returns a+b, and whether the sum overflows 256 bits.
func (a uint256) add(b uint256) (uint256, bool) {
	var c uint64
	for i := range a {
		a[i], c = bits.Add64(a[i], b[i], c)
	}
	return a, c != 0
}

// sub returns a-b. a is b or more.
func (a uint256) sub(b uint256) uint256 {
	var borrow uint64
	for i := range a {
		a[i], borrow = bits.Sub64(a[i], b[i], borrow)
	}
	return a
}

// mul128 returns a*b. The product of two integers of 128 bits fits in 256
// bits.
func mul128(a, b uint128) uint256 {
	var p uint256
	for i, x := range [2]uint64{a.lo, a.hi} {
		var carry uint64
		for j, y := range [2]uint64{b.lo, b.hi} {
			hi, lo := bits.Mul64(x, y)
			var c uint64
			p[i+j], c = bits.Add64(p[i+j], lo, 0)
			hi += c
			p[i+j], c = bits.Add64(p[i+j], carry, 0)
			carry = hi + c
		}
		p[i+2] = carry
	}
	return p
}

// mul64 returns a*m, and whether the product overflows 256 bits.
func (a uint256) mul64(m uint64) (uint256, bool) {
	var carry uint64
	for i := range a {
		hi, lo := bits.Mul64(a[i], m)
		var c uint64
		a[i], c = bits.Add64(lo, carry, 0)
		carry = hi + c
	}
	return a, carry != 0
}

// mulPow10 returns a*10^n, and whether the product overflows 256 bits. n is
// 0 or more.
func (a uint256) mulPow10(n int) (uint256, bool) {
	for n > 0 {
		k := min(n, pow10Max64)
		var overflow bool
		if a, overflow = a.mul64(pow10[k].lo); overflow {
			return uint256{}, true
		}
		n -= k
	}
	return a, false
}

// divmod64 returns a/d and a%d. d is not 0.
func (a uint256) divmod64(d uint64) (uint256, uint64) {
	var r uint64
	for i := len(a) - 1; i >= 0; i-- {
		a[i], r = bits.Div64(r, a[i], d)
	}
	return a, r
}

// divmod returns u/v and u%v. v is not 0.
//
// It is the long division of Knuth (The Art of Computer Programming, Vol. 2,
// 4.3.1, Algorithm D) in words of 64 bits: each step guesses a word of the
// quotient from the two highest words of the rest and the highest word of
// the divisor, which are shifted so that the divisor has its highest bit
// set. The guess is at most 2 too large, and the step corrects it.
func divmod(u, v uint256) (q, r uint256) {
	n, m := v.words(), u.words()
	if m < n {
		return uint256{}, u
	}
	if n == 1 {
		q, r[0] = u.divmod64(v[0])
		return q, r
	}
	// Shift v so that its highest word has its highest bit set, and u by as
	// many bits, into one more word.
	s := uint(bits.LeadingZeros64(v[n-1]))
	var vn uint256
	for i := n - 1; i > 0; i-- {
		vn[i] = v[i]<<s | v[i-1]>>(64-s)
	}
	vn[0] = v[0] << s
	var un [len(u) + 1]uint64
	un[m] = u[m-1] >> (64 - s)
	for i := m - 1; i > 0; i-- {
		un[i] = u[i]<<s | u[i-1]>>(64-s)
	}
	un[0] = u[0] << s
	for j := m - n; j >= 0; j-- {
		q[j] = divStep(un[j:j+n+1], vn[:n])
	}
	// Shift the rest back.
	for i := range n - 1 {
		r[i] = un[i]>>s | un[i+1]<<(64-s)
	}
	r[n-1] = un[n-1] >> s
	return q, r
}

// divStep is one step of divmod: it returns the word of the quotient of u by
// v, and leaves the rest in u. v has two words or more and its highest bit
// set, u has one more word than v, and the quotient fits in one word.
func divStep(u, v []uint64) uint64 {
	n := len(v)
	// Guess the word from the two highest words of u and the highest word
	// of v. The quotient fits in one word, so u[n] is at most v[n-1]. When
	// it is v[n-1], the guess is the largest word.
	var qhat, rhat uint64
	// rhatOver is true when rhat does not fit in a word.
	rhatOver := false
	if u[n] >= v[n-1] {
		qhat = ^uint64(0)
		var c uint64
		rhat, c = bits.Add64(u[n-1], v[n-1], 0)
		rhatOver = c != 0
	} else {
		qhat, rhat = bits.Div64(u[n], u[n-1], v[n-1])
	}
	// Make the guess smaller while it is too large for the next word. The
	// test needs rhat to fit in a word.
	for !rhatOver {
		hi, lo := bits.Mul64(qhat, v[n-2])
		if hi < rhat || hi == rhat && lo <= u[n-2] {
			break
		}
		qhat--
		var c uint64
		rhat, c = bits.Add64(rhat, v[n-1], 0)
		rhatOver = c != 0
	}
	// Subtract qhat*v from u.
	var carry, borrow uint64
	for i := range n {
		hi, lo := bits.Mul64(qhat, v[i])
		var c uint64
		lo, c = bits.Add64(lo, carry, 0)
		carry = hi + c
		u[i], borrow = bits.Sub64(u[i], lo, borrow)
	}
	u[n], borrow = bits.Sub64(u[n], carry, borrow)
	if borrow != 0 {
		// The guess was still 1 too large: add v back.
		qhat--
		var c uint64
		for i := range n {
			u[i], c = bits.Add64(u[i], v[i], c)
		}
		u[n] += c
	}
	return qhat
}
