// Package auditwhole is the independent integer arithmetic used by Earth
// auditors. It must not call the producer's seshat/whole implementation.
package auditwhole

import (
	"errors"
	"math"
	"math/big"
	"math/bits"

	"github.com/origin-realm/origin/world/earth/model"
)

var ErrRange = errors.New("audit whole: integer is outside its signed representation")
var ErrShape = errors.New("audit whole: invalid area, share, or remainder")

var lower = new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 127))
var upper = new(big.Int).Lsh(big.NewInt(1), 127)

// MulDiv uses an unbounded independent intermediate. Quotient and remainder
// follow Go's signed division (toward zero), with a strictly positive divisor.
func MulDiv(a, b, divisor int64) (int64, int64, error) {
	if divisor <= 0 {
		return 0, 0, ErrShape
	}
	n := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	q, r := new(big.Int), new(big.Int)
	q.QuoRem(n, big.NewInt(divisor), r)
	if !q.IsInt64() {
		return 0, 0, ErrRange
	}
	return q.Int64(), r.Int64(), nil
}

// Decode decodes two's complement directly, without any producer codec.
func Decode(w model.WideJ) *big.Int {
	return DecodeInto(new(big.Int), w)
}

// DecodeInto keeps the allocation-free accumulator used by inventory audits.
func DecodeInto(dst *big.Int, w model.WideJ) *big.Int {
	dst.SetInt64(w.High).Lsh(dst, 64)
	var lo big.Int
	lo.SetUint64(w.Low)
	return dst.Add(dst, &lo)
}

func Encode(n *big.Int) (model.WideJ, error) {
	if n == nil || n.Cmp(lower) < 0 || n.Cmp(upper) >= 0 {
		return model.WideJ{}, ErrRange
	}
	// Arithmetic right shift supplies the sign word; the mask extracts the
	// low word without relying on big.Int.Int64's out-of-range behavior.
	mask := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(1))
	lo := new(big.Int).And(n, mask).Uint64()
	hi := new(big.Int).Rsh(new(big.Int).Set(n), 64).Int64()
	return model.WideJ{High: hi, Low: lo}, nil
}

func EnergyUnchecked(e model.Energy, area int64) *big.Int {
	return new(big.Int).Add(new(big.Int).Mul(big.NewInt(e.Jm2), big.NewInt(area)), big.NewInt(e.RemJ))
}

func Energy(e model.Energy, area int64) (*big.Int, error) {
	if area <= 0 || e.RemJ < 0 || e.RemJ >= area {
		return nil, ErrShape
	}
	return EnergyUnchecked(e, area), nil
}

func EncodeEnergy(n *big.Int, area int64) (model.Energy, error) {
	if n == nil || area <= 0 {
		return model.Energy{}, ErrShape
	}
	q, r := new(big.Int), new(big.Int)
	q.DivMod(n, big.NewInt(area), r)
	if !q.IsInt64() {
		return model.Energy{}, ErrRange
	}
	return model.Energy{Jm2: q.Int64(), RemJ: r.Int64()}, nil
}

// DailyBig preserves the stability checker's arbitrary-precision quotient.
// Signed division truncates toward zero, including a rate reversal's carry.
func DailyBig(rate, area, prior int64) (*big.Int, int64, error) {
	if area <= 0 || prior <= -1_000_000_000 || prior >= 1_000_000_000 {
		return nil, 0, ErrShape
	}
	n := new(big.Int).Mul(big.NewInt(rate), big.NewInt(area))
	n.Mul(n, big.NewInt(86_400)).Add(n, big.NewInt(prior))
	q, r := new(big.Int), new(big.Int)
	q.QuoRem(n, big.NewInt(1_000_000_000), r)
	return q, r.Int64(), nil
}

func Daily(rate, area, prior int64) (int64, int64, error) {
	q, r, err := DailyBig(rate, area, prior)
	if err != nil {
		return 0, 0, err
	}
	// A signed forcing is later split into nonnegative evaporation and dew.
	// Its opposite must also fit; -MinInt64 is not representable.
	if !q.IsInt64() || q.Int64() == math.MinInt64 {
		return 0, 0, ErrRange
	}
	return q.Int64(), r, nil
}

// Prefix is the cumulative nonnegative share. Callers subtract adjacent
// prefixes, not independently rounded fragments, so complete cuts conserve.
func Prefix(value, part, total int64) (int64, error) {
	if value < 0 || part < 0 || total <= 0 || part > total {
		return 0, ErrShape
	}
	q, ok := CompactShare(value, part, total)
	if !ok {
		return 0, ErrRange
	}
	return q, nil
}

// EmptyPrefix handles an absent pool explicitly. A nonzero value or share
// cannot be smuggled through a zero denominator as a zero payment.
func EmptyPrefix(value, part, total int64) (int64, error) {
	if total == 0 && value == 0 && part == 0 {
		return 0, nil
	}
	return Prefix(value, part, total)
}

// Partition is an interval of adjacent cumulative shares.
func Partition(value, before, after, total int64) (int64, error) {
	if before < 0 || after < before || after > total {
		return 0, ErrShape
	}
	left, err := Prefix(value, before, total)
	if err != nil {
		return 0, err
	}
	right, err := Prefix(value, after, total)
	if err != nil {
		return 0, err
	}
	return right - left, nil
}

func Add64(a, b int64) (int64, bool) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, false
	}
	return a + b, true
}

func Sub64(a, b int64) (int64, bool) {
	if (b > 0 && a < math.MinInt64+b) || (b < 0 && a > math.MaxInt64+b) {
		return 0, false
	}
	return a - b, true
}

// CompactHeat and CompactParcel preserve the auditor's word-only fast path.
// False requests the original big.Int audit; it never accepts an overflow.
func CompactHeat(a, b model.WideJ, subtract bool) (model.WideJ, bool) {
	var low, high, carry uint64
	if subtract {
		low, carry = bits.Sub64(a.Low, b.Low, 0)
		high, _ = bits.Sub64(uint64(a.High), uint64(b.High), carry)
	} else {
		low, carry = bits.Add64(a.Low, b.Low, 0)
		high, _ = bits.Add64(uint64(a.High), uint64(b.High), carry)
	}
	out := model.WideJ{High: int64(high), Low: low}
	if subtract {
		if (a.High < 0) != (b.High < 0) && (out.High < 0) != (a.High < 0) {
			return model.WideJ{}, false
		}
	} else if (a.High < 0) == (b.High < 0) && (out.High < 0) != (a.High < 0) {
		return model.WideJ{}, false
	}
	return out, true
}

func CompactShare(value, part, total int64) (int64, bool) {
	if value < 0 || part < 0 || total <= 0 || part > total {
		return 0, false
	}
	hi, lo := bits.Mul64(uint64(value), uint64(part))
	if hi >= uint64(total) {
		return 0, false
	}
	q, _ := bits.Div64(hi, lo, uint64(total))
	if q > math.MaxInt64 {
		return 0, false
	}
	return int64(q), true
}

// CompactParcel divides a three-word magnitude and restores its sign. This
// matches big.Int.Quo even at the signed-128 minimum.
func CompactParcel(j model.WideJ, kg, mass int64) (model.WideJ, bool) {
	if kg < 0 || mass <= 0 || kg > mass {
		return model.WideJ{}, false
	}
	hi, lo := uint64(j.High), j.Low
	negative := j.High < 0
	if negative {
		var borrow uint64
		lo, borrow = bits.Sub64(0, lo, 0)
		hi, _ = bits.Sub64(0, hi, borrow)
	}
	carry, bottom := bits.Mul64(lo, uint64(kg))
	top, middle := bits.Mul64(hi, uint64(kg))
	middle, carry = bits.Add64(middle, carry, 0)
	top, overflow := bits.Add64(top, 0, carry)
	if overflow != 0 {
		return model.WideJ{}, false
	}
	divisor := uint64(mass)
	qTop, rem := top/divisor, top%divisor
	qHigh, rem := bits.Div64(rem, middle, divisor)
	qLow, _ := bits.Div64(rem, bottom, divisor)
	if qTop != 0 || (!negative && qHigh > math.MaxInt64) ||
		(negative && (qHigh > uint64(1)<<63 || (qHigh == uint64(1)<<63 && qLow != 0))) {
		return model.WideJ{}, false
	}
	if negative {
		var borrow uint64
		qLow, borrow = bits.Sub64(0, qLow, 0)
		qHigh, _ = bits.Sub64(0, qHigh, borrow)
	}
	return model.WideJ{High: int64(qHigh), Low: qLow}, true
}
