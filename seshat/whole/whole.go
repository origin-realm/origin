// Package whole implements checked integer arithmetic for exact quantities.
// It does not decide how fractional physical inputs are rounded to integers.
package whole

import (
	"errors"
	"math"
	"math/bits"
)

var (
	// ErrRange means a result cannot fit in its signed or unsigned representation.
	ErrRange = errors.New("whole: result outside integer range")
	// ErrShape means the area, divisor, share, or remainder is invalid.
	ErrShape = errors.New("whole: invalid area, divisor, share, or remainder")
)

// MulDivCarry returns the quotient and remainder of (a*b+carry)/divisor.
// The 128-bit numerator is exact; the quotient must fit in uint64.
func MulDivCarry(a, b, carry, divisor uint64) (uint64, uint64, error) {
	hi, lo := bits.Mul64(a, b)
	lo, carry = bits.Add64(lo, carry, 0)
	// Even the maximum 64-bit product plus a full 64-bit carry fits.
	return divideWord(hi+carry, lo, divisor)
}

func divideWord(hi, lo, divisor uint64) (uint64, uint64, error) {
	if divisor == 0 {
		return 0, 0, ErrShape
	}
	if hi >= divisor {
		return 0, 0, ErrRange
	}
	q, r := bits.Div64(hi, lo, divisor)
	return q, r, nil
}

// MulDiv returns the signed quotient and remainder of a*b/divisor, truncating
// toward zero. The divisor must be positive.
func MulDiv(a, b, divisor int64) (int64, int64, error) {
	if divisor <= 0 {
		return 0, 0, ErrShape
	}
	q, r, err := MulDivCarry(magnitude(a), magnitude(b), 0, uint64(divisor))
	if err != nil {
		return 0, 0, err
	}
	return signedQuotient(q, r, (a < 0) != (b < 0))
}

func magnitude(value int64) uint64 {
	if value < 0 {
		return -uint64(value)
	}
	return uint64(value)
}

func signedQuotient(q, r uint64, negative bool) (int64, int64, error) {
	if negative && q == uint64(1)<<63 {
		return math.MinInt64, -int64(r), nil
	}
	if q > math.MaxInt64 {
		return 0, 0, ErrRange
	}
	if negative {
		return -int64(q), -int64(r), nil
	}
	return int64(q), int64(r), nil
}

// Share is the prefix floor(amount*part/total) for nonnegative amounts and
// 0 <= part <= total. An empty distribution (0,0,0) has a zero prefix.
func Share(amount, part, total int64) (int64, error) {
	if amount == 0 && part == 0 && total == 0 {
		return 0, nil
	}
	if amount < 0 || part < 0 || part > total {
		return 0, ErrShape
	}
	q, _, err := MulDiv(amount, part, total)
	return q, err
}

// AreaPart gives the amount assigned to [before, after) by subtracting two
// rounded prefixes. Adjacent intervals partitioning [0,total) conserve amount.
func AreaPart(amount, before, after, total int64) (int64, error) {
	if before > after {
		return 0, ErrShape
	}
	upper, err := Share(amount, after, total)
	if err != nil {
		return 0, err
	}
	lower, err := Share(amount, before, total)
	if err != nil {
		return 0, err
	}
	return upper - lower, nil
}

const (
	SecondsPerDay = 86_400
	FluxScale     = 1_000_000_000 // Nanokilograms per kilogram.
)

// DailyFlux integrates a signed rate in nanokilograms per m² per second and
// adds the previous sub-kilogram carry. The remainder has the numerator's sign.
// The legacy flux range is symmetric: MinInt64 cannot become positive dew.
func DailyFlux(rate int32, area, previous int64) (int64, int64, error) {
	if area <= 0 || previous <= -FluxScale || previous >= FluxScale {
		return 0, 0, ErrShape
	}
	numerator := ProductWide(int64(rate)*SecondsPerDay, area)
	numerator, err := AddWideJ(numerator, WideJFromInt64(previous))
	if err != nil {
		return 0, 0, err
	}
	q, r, err := DivWide(numerator, FluxScale)
	if q == math.MinInt64 {
		return 0, 0, ErrRange
	}
	return q, r, err
}
