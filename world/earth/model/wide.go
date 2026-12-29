package model

import (
	"errors"
	"math"
	"math/big"
	"math/bits"
)

var (
	errWideJRange = errors.New("earth: joules exceed the signed 128-bit range")
	errWideJValue = errors.New("earth: joules must be finite and non-nil")
	wideJModulus  = new(big.Int).Lsh(big.NewInt(1), 128)
	wideJMinimum  = new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 127))
	wideJMaximum  = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 127), big.NewInt(1))
)

// WideJFromBig copies an exact integer number of joules into signed 128-bit
// two's complement. It neither aliases nor changes value.
func WideJFromBig(value *big.Int) (WideJ, error) {
	if value == nil {
		return WideJ{}, errWideJValue
	}
	if value.Cmp(wideJMinimum) < 0 || value.Cmp(wideJMaximum) > 0 {
		return WideJ{}, errWideJRange
	}
	encoded := new(big.Int).Set(value)
	if encoded.Sign() < 0 {
		encoded.Add(encoded, wideJModulus)
	}
	low := encoded.Uint64()
	high := new(big.Int).Rsh(encoded, 64).Uint64()
	return WideJ{High: int64(high), Low: low}, nil
}

// BigInt returns a new exact integer. Editing it cannot change the word pair.
func (value WideJ) BigInt() *big.Int {
	decoded := new(big.Int).SetUint64(uint64(value.High))
	decoded.Lsh(decoded, 64)
	decoded.Add(decoded, new(big.Int).SetUint64(value.Low))
	if value.High < 0 {
		decoded.Sub(decoded, wideJModulus)
	}
	return decoded
}

// RoundWideJ rounds finite binary floating-point joules to the nearest integer,
// with exact half cases away from zero. Conversion preserves that rounded
// binary value; it cannot recover precision already lost by the caller.
func RoundWideJ(value float64) (WideJ, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return WideJ{}, errWideJValue
	}
	rounded := math.Round(value)
	if rounded < -math.Ldexp(1, 127) || rounded >= math.Ldexp(1, 127) {
		return WideJ{}, errWideJRange
	}
	if rounded == 0 {
		return WideJ{}, nil
	}
	// The rounded binary64 value is already an integer. Decode its 53-bit
	// significand rather than allocating big numbers on every transport face.
	encoded := math.Float64bits(math.Abs(rounded))
	exponent := int(encoded>>52&0x7ff) - 1023
	significand := encoded&((uint64(1)<<52)-1) | uint64(1)<<52
	var high, low uint64
	switch {
	case exponent < 52:
		low = significand >> uint(52-exponent)
	case exponent < 116:
		shift := uint(exponent - 52)
		low = significand << shift
		high = significand >> (64 - shift)
	default:
		high = significand << uint(exponent-116)
	}
	result := WideJ{High: int64(high), Low: low}
	if rounded >= 0 {
		return result, nil
	}
	if rounded == -math.Ldexp(1, 127) {
		return result, nil // The minimum's magnitude has the same bit pattern.
	}
	return NegateWideJ(result)
}

// AddWideJ returns an exact sum or refuses signed overflow.
func AddWideJ(left, right WideJ) (WideJ, error) {
	low, carry := bits.Add64(left.Low, right.Low, 0)
	high, _ := bits.Add64(uint64(left.High), uint64(right.High), carry)
	result := WideJ{High: int64(high), Low: low}
	if (left.High < 0) == (right.High < 0) && (result.High < 0) != (left.High < 0) {
		return WideJ{}, errWideJRange
	}
	return result, nil
}

// NegateWideJ refuses the one signed value with no representable opposite.
func NegateWideJ(value WideJ) (WideJ, error) {
	if value.High == math.MinInt64 && value.Low == 0 {
		return WideJ{}, errWideJRange
	}
	low, carry := bits.Add64(^value.Low, 1, 0)
	high, _ := bits.Add64(^uint64(value.High), 0, carry)
	return WideJ{High: int64(high), Low: low}, nil
}

// EnergyFromWideJ normalizes a whole-cell number of joules against area. A
// negative result uses floor division, so its remainder is still in [0,area).
func EnergyFromWideJ(value WideJ, area int64) (Energy, error) {
	if area <= 0 {
		return Energy{}, errEnergyShape
	}
	high, low := uint64(value.High), value.Low
	negative := value.High < 0
	if negative {
		var carry uint64
		low, carry = bits.Add64(^low, 1, 0)
		high, _ = bits.Add64(^high, 0, carry)
	}
	if high >= uint64(area) {
		return Energy{}, errEnergyRange
	}
	quotient, remainder := bits.Div64(high, low, uint64(area))
	if !negative {
		if quotient > math.MaxInt64 {
			return Energy{}, errEnergyRange
		}
		return Energy{Jm2: int64(quotient), RemJ: int64(remainder)}, nil
	}
	if remainder == 0 {
		if quotient > uint64(math.MaxInt64)+1 {
			return Energy{}, errEnergyRange
		}
		return Energy{Jm2: -int64(quotient)}, nil
	}
	if quotient > math.MaxInt64 {
		return Energy{}, errEnergyRange
	}
	return Energy{Jm2: -int64(quotient) - 1, RemJ: area - int64(remainder)}, nil
}

// WideJFromEnergy preserves both the area quotient and the whole-cell joule
// remainder. Invalid, noncanonical representations are refused.
func WideJFromEnergy(value Energy, area int64) (WideJ, error) {
	if area <= 0 || value.RemJ < 0 || value.RemJ >= area {
		return WideJ{}, errEnergyShape
	}
	negative := value.Jm2 < 0
	magnitude := uint64(value.Jm2)
	if negative {
		magnitude = -magnitude
	}
	high, low := bits.Mul64(magnitude, uint64(area))
	result := WideJ{High: int64(high), Low: low}
	if negative {
		var err error
		result, err = NegateWideJ(result)
		if err != nil {
			return WideJ{}, err
		}
	}
	return AddWideJ(result, WideJ{Low: uint64(value.RemJ)})
}
