package v3audit

import (
	"math/big"
	"math/bits"
	"slices"
)

type waterBalancePool struct {
	bedMM int64
	area  uint64
	mass  uint64
}

func (p waterBalancePool) level() *big.Rat {
	var divisor, mass big.Int
	height := new(big.Rat).SetFrac(mass.SetUint64(p.mass), divisor.SetUint64(p.area))
	var bed big.Rat
	return height.Add(height, bed.SetInt64(p.bedMM))
}

// Independent reference for the common receiving head. The recipient at H
// takes A_r(H-z_r)-m_r; donor i gives clamp(A_i(z_i-H)+m_i, 0, m_i).
//
// In ascending H, a donor's contribution is first constant (all its water),
// then linear (as H passes its bed), then zero (at its old wet surface).
// Sweep those breakpoints in order. In each segment solve the affine balance
// exactly and test whether the root is before the next breakpoint. No trial
// flows, receipt claims, iteration tolerances or signed energy are involved
// in finding the root. The prescribed debit rounds each donor down once.
func auditWaterBalance(target waterBalancePool, donors []waterBalancePool) [4]int64 {
	if paid, ok := boundedWaterBalance(target, donors); ok {
		return paid
	}
	return wideWaterBalance(target, donors)
}

type headBalanceEvent struct {
	num, den uint64
	donor    int
	enters   bool
}

// The head's numerator is measured from the lowest bed in this group.
// Products used for comparisons and final rounding have two words; when the
// centered numerator or area sum does not fit one word, use the wide path.
func boundedWaterBalance(target waterBalancePool, donors []waterBalancePool) ([4]int64, bool) {
	var paid [4]int64
	origin := target.bedMM
	for _, p := range donors {
		origin = min(origin, p.bedMM)
	}
	poolNumerator := func(p waterBalancePool) (bed, num uint64, valid bool) {
		bed = uint64(p.bedMM) - uint64(origin) // nonnegative, even across zero
		hi, lo := bits.Mul64(bed, p.area)
		num, carry := bits.Add64(lo, p.mass, 0)
		return bed, num, hi == 0 && carry == 0
	}
	_, numerator, ok := poolNumerator(target)
	if !ok {
		return paid, false
	}
	denominator := target.area
	var levels [4]uint64
	var events [8]headBalanceEvent
	for i, p := range donors {
		bed, level, ok := poolNumerator(p)
		if !ok {
			return paid, false
		}
		levels[i] = level
		events[2*i] = headBalanceEvent{bed, 1, i, true}
		events[2*i+1] = headBalanceEvent{level, p.area, i, false}
		var carry uint64
		numerator, carry = bits.Add64(numerator, p.mass, 0)
		if carry != 0 {
			return paid, false
		}
	}
	breaks := events[:2*len(donors)]
	slices.SortFunc(breaks, func(a, b headBalanceEvent) int {
		return compareHeadRatios(a.num, a.den, b.num, b.den)
	})
	for _, e := range breaks {
		if compareHeadRatios(numerator, denominator, e.num, e.den) <= 0 {
			break
		}
		p, level := donors[e.donor], levels[e.donor]
		if e.enters {
			var carry uint64
			numerator, carry = bits.Add64(numerator-p.mass, level, 0)
			if carry != 0 {
				return paid, false
			}
			denominator, carry = bits.Add64(denominator, p.area, 0)
			if carry != 0 {
				return paid, false
			}
		} else {
			numerator -= level
			denominator -= p.area
		}
	}
	for i, p := range donors {
		paid[i] = debitAtWaterBalance(levels[i], p.area, p.mass, numerator, denominator)
	}
	return paid, true
}

func debitAtWaterBalance(level, area, mass, rootNum, rootDen uint64) int64 {
	levelHi, levelLo := bits.Mul64(level, rootDen)
	rootHi, rootLo := bits.Mul64(rootNum, area)
	deltaLo, borrow := bits.Sub64(levelLo, rootLo, 0)
	deltaHi, borrow := bits.Sub64(levelHi, rootHi, borrow)
	if borrow != 0 {
		return 0
	}
	massHi, massLo := bits.Mul64(mass, rootDen)
	if deltaHi > massHi || (deltaHi == massHi && deltaLo >= massLo) {
		return int64(mass)
	}
	debit, _ := bits.Div64(deltaHi, deltaLo, rootDen) // quotient < actual stock
	return int64(debit)
}

func wideWaterBalance(target waterBalancePool, donors []waterBalancePool) [4]int64 {
	type breakpoint struct {
		head   *big.Rat
		i      int
		enters bool
	}
	poolNumerator := func(p waterBalancePool) *big.Int {
		amount := new(big.Int).Mul(big.NewInt(p.bedMM), new(big.Int).SetUint64(p.area))
		return amount.Add(amount, new(big.Int).SetUint64(p.mass))
	}
	numerator, denominator := poolNumerator(target), new(big.Int).SetUint64(target.area)
	var levels [4]*big.Int
	var events [8]breakpoint
	for i, p := range donors {
		levels[i] = poolNumerator(p)
		events[2*i] = breakpoint{new(big.Rat).SetInt64(p.bedMM), i, true}
		events[2*i+1] = breakpoint{p.level(), i, false}
		numerator.Add(numerator, new(big.Int).SetUint64(p.mass))
	}
	breaks := events[:2*len(donors)]
	slices.SortFunc(breaks, func(a, b breakpoint) int { return a.head.Cmp(b.head) })
	var root big.Rat
	for _, event := range breaks {
		if root.SetFrac(numerator, denominator).Cmp(event.head) <= 0 {
			break
		}
		p := donors[event.i]
		area := new(big.Int).SetUint64(p.area)
		if event.enters {
			numerator.Sub(numerator, new(big.Int).SetUint64(p.mass))
			numerator.Add(numerator, levels[event.i])
			denominator.Add(denominator, area)
		} else {
			numerator.Sub(numerator, levels[event.i])
			denominator.Sub(denominator, area)
		}
	}
	root.SetFrac(numerator, denominator)
	var paid [4]int64
	for i, p := range donors {
		d := new(big.Rat).Sub(p.level(), &root)
		if d.Sign() <= 0 {
			continue
		}
		d.Mul(d, new(big.Rat).SetInt64(int64(p.area)))
		m := new(big.Int).Quo(d.Num(), d.Denom())
		if mass := new(big.Int).SetUint64(p.mass); m.Cmp(mass) > 0 {
			m = mass
		}
		paid[i] = m.Int64()
	}
	return paid
}
