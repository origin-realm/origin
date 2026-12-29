package nearest

import (
	"math"
	"math/big"
	"math/bits"
)

// For positive, finite x, x = m * 2^(e-52), 2^52 <= m < 2^53.
func normalized(x float64) (m uint64, e int) {
	f, k := math.Frexp(x)
	return uint64(f * 0x1p53), k - 1
}

// Compare u^3 with m << shift. Here u < 2^54 and 104 <= shift <= 109,
// so both are strictly smaller than 2^162.
func cubeLE(u, m uint64, shift uint) bool {
	h, l := bits.Mul64(u, u)
	a, b := bits.Mul64(h, u)
	c, d := bits.Mul64(l, u)
	b, carry := bits.Add64(b, c, 0)
	a += carry
	top, mid := m>>(128-shift), m<<(shift-64)
	return a < top || a == top && (b < mid || b == mid && d == 0)
}

// Cbrt returns the real cube root. Determine the 53 significand bits
// by exact integer comparisons, then compare the cubed midpoint.
// A tie is impossible: the odd cube cannot equal a multiple of 2^107.
func Cbrt(x float64) float64 {
	if x == 0 || math.IsInf(x, 0) || math.IsNaN(x) {
		return canonical(x)
	}
	m, e := normalized(math.Abs(x))
	r := (e%3 + 3) % 3
	shift := uint(104 + r)
	z := uint64(1) << 52
	for bit := uint64(1) << 51; bit != 0; bit >>= 1 {
		if cubeLE(z|bit, m, shift) {
			z |= bit
		}
	}
	if cubeLE(2*z+1, m, shift+3) {
		z++
	}
	return math.Copysign(math.Ldexp(float64(z), (e-r)/3-52), x)
}

// Hypot returns sqrt(x*x+y*y) without intermediate overflow or underflow.
// An infinite argument takes precedence over a NaN.
func Hypot(x, y float64) float64 {
	x, y = math.Abs(x), math.Abs(y)
	if math.IsInf(x, 1) || math.IsInf(y, 1) {
		return math.Inf(1)
	}
	if math.IsNaN(x) || math.IsNaN(y) {
		return canonical(math.NaN())
	}
	if x < y {
		x, y = y, x
	}
	if y == 0 {
		return x
	}
	a, e := normalized(x)
	b, f := normalized(y)
	// y/x < 2^-27, so hypot-x < x*2^-55.
	if e-f >= 28 {
		return x
	}
	// Fast path: compute the residual of the rounded root, including both
	// square errors and the addition error. A midpoint takes the exact path.
	if e >= -1021 && e <= 1021 {
		u, v := float64(a)*0x1p-52, math.Ldexp(float64(b), f-e-52)
		uu, vv := float64(u*u), float64(v*v)
		sum := uu + vv
		rem := ((uu - sum) + vv) + math.FMA(u, u, -uu) + math.FMA(v, v, -vv)
		h := math.Sqrt(sum)
		l := (math.FMA(-h, h, sum) + rem) / (2 * h)
		// u,v <= 2 and 1 <= h < 3. All residuals are below 2^-48;
		// lost low products, linearization and rounding are below 2^-94.
		if low := h + (l - 0x1p-90); low == h+(l+0x1p-90) {
			return math.Ldexp(low, e)
		}
	}
	return hypotExact(a, b, e, f)
}

// Compute s in units of 2^(2*(f-52)). For the final ulp choose the
// coarser of the normal spacing at the root and subnormal spacing.
// Compare 4s with (2q+1)^2 in the same units, including overflow ties.
func hypotExact(a, b uint64, e, f int) float64 {
	var s, t, q big.Int
	s.SetUint64(a)
	s.Mul(&s, &s).Lsh(&s, uint(2*(e-f)))
	t.SetUint64(b)
	s.Add(&s, t.Mul(&t, &t))
	shift := uint(max((s.BitLen()-1)/2-52, -1022-f))
	q.Sqrt(&s).Rsh(&q, shift)
	z := q.Uint64()
	t.SetUint64(2*z + 1)
	t.Mul(&t, &t).Lsh(&t, 2*shift)
	c := s.Lsh(&s, 2).Cmp(&t)
	if c > 0 || c == 0 && z&1 != 0 {
		z++
	}
	return math.Ldexp(float64(z), f-52+int(shift))
}
