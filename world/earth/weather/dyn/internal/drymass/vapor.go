package drymass

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
)

type vaporLedger struct {
	kg, next         []int64
	carry, nextCarry []vaporFraction
	paymentDen       []big.Int
	remaining        []int64
	transfers        []int64
}

// vaporFraction is the exact fractional kg left over from prior payments.
// A zero denominator denotes zero, allowing allocations to stay lazy.
type vaporFraction struct {
	numerator   big.Int
	denominator big.Int
}

func (v *vaporLedger) stage() {
	copy(v.next, v.kg)
	for i := range v.carry {
		v.nextCarry[i].numerator.Set(&v.carry[i].numerator)
		v.nextCarry[i].denominator.Set(&v.carry[i].denominator)
	}
}

// checkCarryBudget acts only on staged fractions. Reduce a fraction exactly
// before refusing it, so a large but reducible representation costs no vapor
// and does not itself prevent a step. The caller commits only after all checks.
func (v *vaporLedger) checkCarryBudget(maxBits int) error {
	var divisor big.Int
	for i := range v.nextCarry {
		carry := &v.nextCarry[i]
		if carry.denominator.BitLen() <= maxBits {
			continue
		}
		divisor.GCD(nil, nil, &carry.numerator, &carry.denominator)
		carry.numerator.Quo(&carry.numerator, &divisor)
		carry.denominator.Quo(&carry.denominator, &divisor)
		if need := carry.denominator.BitLen(); need > maxBits {
			return fmt.Errorf("vapor carry: cell %d needs %d denominator bits, limit %d", i, need, maxBits)
		}
	}
	return nil
}

func (v *vaporLedger) commit() {
	v.kg, v.next = v.next, v.kg
	v.carry, v.nextCarry = v.nextCarry, v.carry
}

// SetVapor initializes or replaces the nonnegative whole kilograms of vapor.
func (l *Ledger) SetVapor(kg []int64) error {
	if len(kg) != len(l.stocks) {
		return fmt.Errorf("vapor: got %d cells, want %d", len(kg), len(l.stocks))
	}
	for i, v := range kg {
		if v < 0 {
			return fmt.Errorf("vapor: negative stock in cell %d: %d kg", i, v)
		}
	}
	if l.vapor == nil {
		l.vapor = &vaporLedger{
			kg: make([]int64, len(kg)), next: make([]int64, len(kg)),
			carry: make([]vaporFraction, len(kg)), nextCarry: make([]vaporFraction, len(kg)),
			paymentDen: make([]big.Int, len(kg)),
			remaining:  make([]int64, len(kg)), transfers: make([]int64, len(l.faces)),
		}
	}
	copy(l.vapor.kg, kg)
	return nil
}

// Vapor reads committed whole kilograms and a display-only approximation of
// the exact carry. The displayed fraction is never used to make a payment.
func (l *Ledger) Vapor(kg []int64, remainder []float64) {
	copy(kg, l.vapor.kg)
	for i := range min(len(remainder), len(l.vapor.carry)) {
		carry := &l.vapor.carry[i]
		remainder[i] = 0
		if carry.numerator.Sign() > 0 {
			var ratio big.Rat
			ratio.SetFrac(&carry.numerator, &carry.denominator)
			value, _ := ratio.Float64()
			remainder[i] = min(value, math.Nextafter(1, 0))
		}
	}
}

func (l *Ledger) payVapor(payment int64) error {
	v := l.vapor
	copy(v.remaining, v.next)
	for i := range v.paymentDen {
		v.paymentDen[i].SetInt64(0)
	}
	var scratch big.Int
	for i, f := range l.faces {
		from, to, dry := f.transfer(payment)
		v.transfers[i] = 0
		if dry == 0 {
			continue
		}
		if dry > l.next[from] || l.next[to] <= 0 {
			return fmt.Errorf("face %d: invalid dry mass in %d -> %d (%d, %d), transfer %d kg",
				i, from, to, l.next[from], l.next[to], dry)
		}
		hi, lo := bits.Mul64(uint64(dry), uint64(v.next[from]))
		base, remainder := bits.Div64(hi, lo, uint64(l.next[from]))
		if remainder != 0 && v.nextCarry[from].add(remainder, l.next[from], &v.paymentDen[from], &scratch) {
			// A nonzero remainder implies base is below the opening vapor
			// stock; one additional kg cannot overflow.
			base++
		}
		// Same-payment incoming vapor cannot be used to pay an outgoing face.
		kg := min(v.remaining[from], int64(base))
		v.remaining[from] -= kg
		v.transfers[i] = kg
	}
	for i, f := range l.faces {
		_, to, _ := f.transfer(payment)
		if v.transfers[i] > math.MaxInt64-v.remaining[to] {
			return fmt.Errorf("face %d: water receipt overflows in cell %d", i, to)
		}
		v.remaining[to] += v.transfers[i]
	}
	for i := range v.nextCarry {
		if v.nextCarry[i].numerator.Sign() == 0 {
			v.nextCarry[i].denominator.SetInt64(0)
		}
	}
	copy(v.next, v.remaining)
	return nil
}

// Every face of a donor in this payment uses the same opening dry stock S.
// Scale N/D to N*S/(D*S) only once, then add remainder*D for each face.
// The numerator is reduced below the denominator after each face, without
// changing the denominator per face. The bounded public request allows at
// most 64*6 payments, each adding at most 63 bits to a donor denominator.
func (v *vaporFraction) add(remainder uint64, dryStock int64, openingDen, scratch *big.Int) bool {
	if openingDen.Sign() == 0 {
		if v.denominator.Sign() == 0 {
			openingDen.SetInt64(1)
		} else {
			openingDen.Set(&v.denominator)
		}
		scratch.SetInt64(dryStock)
		v.numerator.Mul(&v.numerator, scratch)
		v.denominator.Mul(openingDen, scratch)
	}
	scratch.SetUint64(remainder)
	scratch.Mul(scratch, openingDen)
	v.numerator.Add(&v.numerator, scratch)
	if v.numerator.Cmp(&v.denominator) < 0 {
		return false
	}
	v.numerator.Sub(&v.numerator, &v.denominator)
	return true
}
