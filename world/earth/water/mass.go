package water

import (
	"fmt"
	"math"
	"math/bits"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	ppm           = model.PartsPerMillion
	fluxScale     = 1_000_000_000 // native rates are nanokilograms per m² per second
	secondsInDay  = model.SecondsPerDay
	humidityScale = 10_000_000
	maxCellAreaM2 = 1 << 39 // common model's supported cell area bound
)

// divideProduct computes (a*b+carry)/denominator without an overflowing
// intermediate. Quotient and remainder are exact.
func divideProduct(a, b, carry, denominator uint64) (quotient, remainder uint64, ok bool) {
	hi, lo := bits.Mul64(a, b)
	lo, addCarry := bits.Add64(lo, carry, 0)
	hi += addCarry
	if hi >= denominator {
		return 0, 0, false
	}
	quotient, remainder = bits.Div64(hi, lo, denominator)
	return quotient, remainder, true
}

// areaShare floors the selected share; callers always give the complementary
// surface the remaining whole kilograms, so partitioning never loses mass.
func areaShare(amount, share, whole int64) int64 {
	if whole == 0 {
		return 0
	}
	part, _, _ := divideProduct(uint64(amount), uint64(share), 0, uint64(whole))
	return int64(part)
}

func massAtDepth(area, kgPerM2 int64) (int64, error) {
	if area > math.MaxInt64/kgPerM2 {
		return 0, fmt.Errorf("water: cell mass at depth %d kg/m² overflows", kgPerM2)
	}
	return area * kgPerM2, nil
}

// rateMass integrates a day plus the previous sub-kilogram remainder; signed
// streams truncate toward zero. In particular, a month changing from evaporation
// to condensation can cancel the previous fractional request before it moves mass.
func rateMass(rate int32, area, previous int64) (int64, int64, error) {
	if rate == 0 {
		return 0, previous, nil
	}
	sign := int64(1)
	if rate < 0 {
		sign = -1
	}
	// Divide first so the opposite-sign previous remainder can borrow from the
	// quotient rather than wrapping an unsigned numerator.
	q, r, ok := divideProduct(uint64(int64(rate)*sign*secondsInDay), uint64(area), 0, fluxScale)
	if !ok {
		return 0, 0, fmt.Errorf("water: daily flux overflows")
	}
	remainder := int64(r) + previous*sign
	switch {
	case remainder >= fluxScale:
		if q == math.MaxUint64 {
			return 0, 0, fmt.Errorf("water: daily flux overflows")
		}
		q++
		remainder -= fluxScale
	case remainder < 0 && q > 0:
		q--
		remainder += fluxScale
	}
	if q > math.MaxInt64 {
		return 0, 0, fmt.Errorf("water: daily flux overflows")
	}
	return int64(q) * sign, remainder * sign, nil
}

func addMass(pool *int64, amount int64) error {
	if amount < 0 || *pool > math.MaxInt64-amount {
		return fmt.Errorf("water: storage/flux overflow")
	}
	*pool += amount
	return nil
}
