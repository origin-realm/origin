package whole

import (
	"math"
	"math/big"
	"math/bits"
)

// WideJ is an exact signed 128-bit number in two's complement.
type WideJ struct {
	High int64
	Low  uint64
}

var (
	wideLimit = new(big.Int).Lsh(big.NewInt(1), 127)
	wideMin   = new(big.Int).Neg(wideLimit)
	wideMod   = new(big.Int).Lsh(big.NewInt(1), 128)
)

// WideJFromBig copies value, rejecting nil or a value outside [-2^127,2^127).
func WideJFromBig(value *big.Int) (WideJ, error) {
	if value == nil {
		return WideJ{}, ErrShape
	}
	if value.Cmp(wideMin) < 0 || value.Cmp(wideLimit) >= 0 {
		return WideJ{}, ErrRange
	}
	var encoded big.Int
	encoded.Set(value)
	if encoded.Sign() < 0 {
		encoded.Add(&encoded, wideMod)
	}
	low := encoded.Uint64()
	return WideJ{High: int64(encoded.Rsh(&encoded, 64).Uint64()), Low: low}, nil
}

// BigInt returns an independent, exact copy of value.
func (value WideJ) BigInt() *big.Int {
	var low big.Int
	low.SetUint64(value.Low)
	result := big.NewInt(value.High)
	return result.Add(result.Lsh(result, 64), &low)
}

func WideJFromInt64(value int64) WideJ {
	return WideJ{High: value >> 63, Low: uint64(value)}
}

// ProductWide is exact for every pair of signed 64-bit inputs.
func ProductWide(a, b int64) WideJ {
	hi, lo := bits.Mul64(magnitude(a), magnitude(b))
	if (a < 0) != (b < 0) {
		hi, lo = twosComplement(hi, lo)
	}
	return WideJ{High: int64(hi), Low: lo}
}

func AddWideJ(left, right WideJ) (WideJ, error) {
	lo, carry := bits.Add64(left.Low, right.Low, 0)
	hi, _ := bits.Add64(uint64(left.High), uint64(right.High), carry)
	out := WideJ{High: int64(hi), Low: lo}
	if (left.High < 0) == (right.High < 0) && (out.High < 0) != (left.High < 0) {
		return WideJ{}, ErrRange
	}
	return out, nil
}

func SubtractWideJ(left, right WideJ) (WideJ, error) {
	lo, borrow := bits.Sub64(left.Low, right.Low, 0)
	hi, _ := bits.Sub64(uint64(left.High), uint64(right.High), borrow)
	out := WideJ{High: int64(hi), Low: lo}
	if (left.High < 0) != (right.High < 0) && (out.High < 0) != (left.High < 0) {
		return WideJ{}, ErrRange
	}
	return out, nil
}

func NegateWideJ(value WideJ) (WideJ, error) {
	return SubtractWideJ(WideJ{}, value)
}

func twosComplement(hi, lo uint64) (uint64, uint64) {
	lo, borrow := bits.Sub64(0, lo, 0)
	hi, _ = bits.Sub64(0, hi, borrow)
	return hi, lo
}

func (value WideJ) magnitude() (hi, lo uint64) {
	hi, lo = uint64(value.High), value.Low
	if value.High < 0 {
		return twosComplement(hi, lo)
	}
	return hi, lo
}

// DivWide truncates a wide integer toward zero; the quotient must fit int64.
func DivWide(value WideJ, divisor int64) (int64, int64, error) {
	if divisor <= 0 {
		return 0, 0, ErrShape
	}
	hi, lo := value.magnitude()
	q, r, err := divideWord(hi, lo, uint64(divisor))
	if err != nil {
		return 0, 0, err
	}
	return signedQuotient(q, r, value.High < 0)
}

// ScaleWide truncates value*numerator/denominator toward zero. Two 64-bit
// products give a three-word numerator without first overflowing WideJ.
func ScaleWide(value WideJ, numerator, denominator int64) (WideJ, error) {
	if numerator < 0 || denominator <= 0 {
		return WideJ{}, ErrShape
	}
	hi, lo := value.magnitude()
	carry, bottom := bits.Mul64(lo, uint64(numerator))
	top, middle := bits.Mul64(hi, uint64(numerator))
	middle, carry = bits.Add64(middle, carry, 0)
	top += carry // A magnitude of at most 2^127 times at most 2^63-1 fits.
	divisor := uint64(denominator)
	qHi, rem, err := divideWord(top, middle, divisor)
	if err != nil {
		return WideJ{}, err
	}
	qLo, _ := bits.Div64(rem, bottom, divisor)
	if value.High >= 0 {
		if qHi > math.MaxInt64 {
			return WideJ{}, ErrRange
		}
	} else {
		const sign = uint64(1) << 63
		if qHi > sign || (qHi == sign && qLo != 0) {
			return WideJ{}, ErrRange
		}
		qHi, qLo = twosComplement(qHi, qLo)
	}
	return WideJ{High: int64(qHi), Low: qLo}, nil
}

// AreaPartWide is the difference of two signed, truncation-toward-zero
// prefixes. It preserves total joules even when a scaled numerator exceeds 128 bits.
func AreaPartWide(value WideJ, before, after, total int64) (WideJ, error) {
	if before < 0 || before > after || after > total || total <= 0 {
		return WideJ{}, ErrShape
	}
	upper, err := ScaleWide(value, after, total)
	if err != nil {
		return WideJ{}, err
	}
	lower, err := ScaleWide(value, before, total)
	if err != nil {
		return WideJ{}, err
	}
	return SubtractWideJ(upper, lower)
}
