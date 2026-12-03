package decimal

import (
	"math/big"
	"math/rand/v2"
	"testing"
)

// The tests of the 256-bit integers compare each result with math/big.Int.

func bigOf(a uint256) *big.Int {
	v := new(big.Int)
	for i := len(a) - 1; i >= 0; i-- {
		v.Lsh(v, 64)
		v.Or(v, new(big.Int).SetUint64(a[i]))
	}
	return v
}

// words256 are the words of the integers that the tests build: the words
// at the edges of the steps of the long division, which correct a guess of
// a word of the quotient.
var words256 = []uint64{0, 1, 2, 1<<63 - 1, 1 << 63, 1<<63 + 1, 1<<64 - 2, 1<<64 - 1}

// someUint256 returns integers of each number of words, from the words of
// words256 and from random words.
func someUint256(r *rand.Rand) []uint256 {
	var out []uint256
	for range 3000 {
		var a uint256
		n := r.IntN(len(a) + 1)
		for i := range n {
			if r.IntN(2) == 0 {
				a[i] = words256[r.IntN(len(words256))]
			} else {
				a[i] = r.Uint64()
			}
		}
		out = append(out, a)
	}
	return out
}

func TestDivmodAgreesWithMathBig(t *testing.T) {
	r := rand.New(rand.NewPCG(0x75323536, 1))
	us, vs := someUint256(r), someUint256(r)
	// The pairs of Knuth's test of the step that adds the divisor back, in
	// words of 64 bits: the guess of the word is 1 too large after its
	// correction.
	us = append(us, uint256{0, 0, 1 << 63, 1<<63 - 1}, uint256{3, 0, 1 << 63}, uint256{0, 1<<64 - 2, 0, 1 << 63})
	vs = append(vs, uint256{1, 0, 1 << 63}, uint256{1, 0, 1 << 63}, uint256{1<<64 - 1, 0, 1 << 63})
	for i := range us {
		u, v := us[i], vs[i]
		if v.isZero() {
			continue
		}
		q, rest := divmod(u, v)
		wq, wr := new(big.Int).QuoRem(bigOf(u), bigOf(v), new(big.Int))
		if bigOf(q).Cmp(wq) != 0 || bigOf(rest).Cmp(wr) != 0 {
			t.Errorf("divmod(%s, %s) = %s, %s, want %s, %s", bigOf(u), bigOf(v), bigOf(q), bigOf(rest), wq, wr)
		}
	}
	// Each pair of the integers whose words come from words256.
	var edges []uint256
	for _, w := range words256 {
		for n := 1; n <= 4; n++ {
			var a uint256
			for i := range n {
				a[i] = w
			}
			edges = append(edges, a)
			a[n-1] = words256[(n+len(edges))%len(words256)]
			edges = append(edges, a)
		}
	}
	for _, u := range edges {
		for _, v := range edges {
			if v.isZero() {
				continue
			}
			q, rest := divmod(u, v)
			wq, wr := new(big.Int).QuoRem(bigOf(u), bigOf(v), new(big.Int))
			if bigOf(q).Cmp(wq) != 0 || bigOf(rest).Cmp(wr) != 0 {
				t.Errorf("divmod(%s, %s) = %s, %s, want %s, %s", bigOf(u), bigOf(v), bigOf(q), bigOf(rest), wq, wr)
			}
		}
	}
}

func TestMul128AgreesWithMathBig(t *testing.T) {
	r := rand.New(rand.NewPCG(0x75323536, 2))
	for range 5000 {
		a := uint128{hi: r.Uint64() >> r.IntN(64), lo: r.Uint64()}
		b := uint128{hi: words256[r.IntN(len(words256))], lo: r.Uint64()}
		got := bigOf(mul128(a, b))
		want := new(big.Int).Mul(bigOf(wide(a)), bigOf(wide(b)))
		if got.Cmp(want) != 0 {
			t.Errorf("mul128(%s, %s) = %s, want %s", bigOf(wide(a)), bigOf(wide(b)), got, want)
		}
	}
}
