package nearest

import (
	"math"
	"math/big"

	"github.com/origin-realm/origin/seshat/nearest/internal/crmath"
)

func sumParts(a, b float64) (s, r float64) {
	s = a + b
	v := s - a
	return s, (a - (s - v)) + (b - v)
}

// Expm1 returns exp(x)-1, without rounding exp(x) before subtraction.
func Expm1(x float64) float64 {
	switch {
	case math.IsNaN(x):
		return canonical(x)
	case math.Abs(x) <= 0x1p-54:
		return x
	case x <= -38:
		return -1
	case x >= 710:
		return math.Inf(1)
	}
	// Keep the exponent separate until subtraction and rounding have
	// completed. Near zero we want a relative, not an absolute, error bound.
	if math.Abs(x) >= 0x1p-24 {
		h, l, e := crmath.ExpParts(x)
		unit := math.Ldexp(1, -int(e))
		a, b := sumParts(h, -unit)
		b += l
		err := max(1, unit) * 0x1p-87
		if lo := a + (b - err); lo == a+(b+err) {
			return math.Ldexp(lo, int(e))
		}
	}
	return refine(x, minusOne)
}

// Tanh returns the hyperbolic tangent.
func Tanh(x float64) float64 {
	u := math.Abs(x)
	switch {
	case math.IsNaN(x):
		return canonical(x)
	case u <= 0x1p-28:
		return x
	case u >= 20:
		return math.Copysign(1, x)
	}
	// (exp(2u)-1)/(exp(2u)+1). One compensated division: all three
	// values are scaled by the same power of two, never by a rounded exp.
	h, l, e := crmath.ExpParts(2 * u)
	unit := math.Ldexp(1, -int(e))
	n, nl := sumParts(h, -unit)
	d, dl := sumParts(h, unit)
	q := n / d
	r := (math.FMA(-q, d, n) + ((nl + l) - float64(q*(dl+l)))) / d
	if lo := q + (r - 0x1p-87); lo == q+(r+0x1p-87) {
		return math.Copysign(lo, x)
	}
	return refine(x, hyperbolic)
}

// Log1p returns log(1+x), retaining all bits of the sum.
func Log1p(x float64) float64 {
	switch {
	case math.IsNaN(x) || x < -1:
		return canonical(math.NaN())
	case x == -1:
		return math.Inf(-1)
	case math.Abs(x) <= 0x1p-54 || math.IsInf(x, 1):
		return x
	}
	if y, r := sumParts(1, x); r == 0 {
		return Log(y)
	}
	return refine(x, logarithm)
}

type operation int

const (
	minusOne operation = iota
	hyperbolic
	logarithm
)

// Fixed-point fallback. One unit is 2^-p. Increase precision whenever
// the enclosure straddles a binary64 rounding boundary, never decide
// by comparing two approximate answers to each other.
func refine(x float64, op operation) float64 {
	for p := uint(160); ; p *= 2 {
		one := new(big.Int).Lsh(big.NewInt(1), p)
		m, e := normalized(math.Abs(x))
		a := new(big.Int).Lsh(new(big.Int).SetUint64(m), uint(int(p)+e-52))
		if x < 0 {
			a.Neg(a)
		}
		var y *big.Int
		switch op {
		case logarithm:
			// Write 1+x=2^k*m, 1<=m<2. Both log(m) and log(2)
			// use the same rapidly converging series with |z|<=1/3.
			a.Add(a, one)
			k := a.BitLen() - 1 - int(p)
			base := new(big.Int).Lsh(big.NewInt(1), uint(a.BitLen()-1))
			y = fixedLog(a, base, p)
			if k != 0 {
				ln2 := fixedLog(big.NewInt(2), big.NewInt(1), p)
				y.Add(y, ln2.Mul(ln2, big.NewInt(int64(k))))
			}
		case minusOne:
			y = fixedExp(a, one, p)
			y.Sub(y, one)
		case hyperbolic:
			t := fixedExp(a.Lsh(a, 1), one, p)
			y = new(big.Int).Sub(t, one)
			y.Lsh(y, p).Quo(y, t.Add(t, one))
		}
		// The series have <=p+2 terms, ln2 is multiplied by at most
		// 1024, and exp is squared ten times. Allow 2^30*p ulps in
		// max(1,|result|), including cancellation around zero.
		slack := new(big.Int).Lsh(new(big.Int).SetUint64(uint64(p)), uint(30+max(0, y.BitLen()-int(p))))
		round := func(z *big.Int) float64 {
			f := new(big.Float).SetInt(z)
			v, _ := f.SetMantExp(f, -int(p)).Float64()
			return v
		}
		lo := round(new(big.Int).Sub(y, slack))
		hi := round(new(big.Int).Add(y, slack))
		if math.Float64bits(lo) == math.Float64bits(hi) {
			return lo
		}
	}
}

// log(a/b) = 2(z+z^3/3+...), z=(a-b)/(a+b).
func fixedLog(a, b *big.Int, p uint) *big.Int {
	var z, den, z2, term, t, d big.Int
	z.Sub(a, b).Lsh(&z, p).Quo(&z, den.Add(a, b))
	z2.Mul(&z, &z).Rsh(&z2, p)
	sum := new(big.Int).Set(&z)
	term.Set(&z)
	for n := int64(3); ; n += 2 {
		term.Mul(&term, &z2).Rsh(&term, p)
		if t.Quo(&term, d.SetInt64(n)).Sign() == 0 {
			break
		}
		sum.Add(sum, &t)
	}
	return sum.Lsh(sum, 1)
}

// |a/1024| < 0.7 in real units. Truncate signed terms towards zero.
func fixedExp(a, one *big.Int, p uint) *big.Int {
	var term, d big.Int
	sum := new(big.Int).Set(one)
	term.Set(one)
	for n := int64(1); ; n++ {
		term.Mul(&term, a).Quo(&term, d.Lsh(d.SetInt64(n), p+10))
		if term.Sign() == 0 {
			break
		}
		sum.Add(sum, &term)
	}
	for range 10 {
		sum.Mul(sum, sum).Rsh(sum, p)
	}
	return sum
}
