// Package nearest rounds real functions to binary64 using round-to-nearest,
// ties-to-even. Invalid real results use one quiet NaN; the signs of zeros
// are significant. Pow returns 1 if the exponent is zero or the base is 1.
// If its 256-bit fallback cannot determine the rounding direction, Pow
// panics with an error containing the original binary64 input bits.
//
// The numerical reference checks cover finite input sets; they do not
// prove correct rounding for every input. See INDEPENDENT_REFERENCE.md for
// the corpus-free and private reference paths.
package nearest

import (
	"math"

	"github.com/origin-realm/origin/seshat/nearest/internal/crmath"
)

func canonical(x float64) float64 {
	if math.IsNaN(x) {
		return math.Float64frombits(0x7ff8000000000000)
	}
	return x
}

// Exp returns e raised to x.
func Exp(x float64) float64 { return canonical(crmath.Exp(x)) }

// Log returns the natural logarithm.
func Log(x float64) float64 { return canonical(crmath.Log(x)) }

// Log10 returns the base-ten logarithm.
func Log10(x float64) float64 { return canonical(crmath.Log10(x)) }

// Pow returns x raised to y. As in IEEE pow, x^0 and 1^y equal 1.
// If its 256-bit fallback cannot decide the rounding direction, Pow panics
// with an error containing the original binary64 input bits.
func Pow(x, y float64) float64 {
	if y == 0 || x == 1 {
		return 1
	}
	return canonical(crmath.Pow(x, y))
}

// Sin returns the sine of x radians.
func Sin(x float64) float64 { return canonical(crmath.Sin(x)) }

// Cos returns the cosine of x radians.
func Cos(x float64) float64 { return canonical(crmath.Cos(x)) }

// Sincos returns both independently rounded values in that order.
func Sincos(x float64) (sin, cos float64) {
	s, c := crmath.Sincos(x)
	return canonical(s), canonical(c)
}

// Asin returns the inverse sine in radians.
func Asin(x float64) float64 { return canonical(crmath.Asin(x)) }

// Acos returns the inverse cosine in radians.
func Acos(x float64) float64 { return canonical(crmath.Acos(x)) }

// Atan2 returns the signed angle of (x,y) in radians.
func Atan2(y, x float64) float64 { return canonical(crmath.Atan2(y, x)) }

// Sqrt returns the nonnegative square root, preserving negative zero.
func Sqrt(x float64) float64 { return canonical(math.Sqrt(x)) }

// FMA rounds the exact product plus z once. Keep this instruction
// out of callers so that an ARM disassembly can audit rule bodies.
//
//go:noinline
func FMA(x, y, z float64) float64 {
	// A nonzero exact product retains its sign even if it rounds to zero.
	// Go's software FMA can lose that sign by adding z after rounding.
	if z == 0 && x != 0 && y != 0 && math.Abs(x) < math.Inf(1) && math.Abs(y) < math.Inf(1) {
		return x * y
	}
	return canonical(math.FMA(x, y, z))
}

// MulAdd rounds the product first, then rounds the sum. Unlike FMA
// this intentionally permits overflow or underflow of the product.
func MulAdd(x, y, z float64) float64 { return canonical(float64(x*y) + z) }
