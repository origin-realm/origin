package grid

import (
	"math"
	"math/big"
	"math/bits"
	"strconv"
)

// amount is an exact signed 128-bit extensive amount. Earth's area is less
// than 2^49 m². Even after multiplying by any int64 density and summing the
// modeled reservoirs and 365 days of fluxes, the results fit comfortably.
// Use two words on the per-cell path; decimal conversion is only for receipts.
type amount struct {
	hi int64
	lo uint64
}

func units(value int64) amount {
	return amount{hi: value >> 63, lo: uint64(value)}
}

func product(value, scale int64) amount {
	magnitude := uint64(value)
	if value < 0 {
		magnitude = 0 - magnitude
	}
	result := positiveProduct(magnitude, uint64(scale))
	if value < 0 {
		return amount{}.sub(result)
	}
	return result
}

func positiveProduct(a, b uint64) amount {
	hi, lo := bits.Mul64(a, b)
	return amount{hi: int64(hi), lo: lo}
}

func (a amount) add(b amount) amount {
	lo, carry := bits.Add64(a.lo, b.lo, 0)
	return amount{hi: a.hi + b.hi + int64(carry), lo: lo}
}

func (a amount) sub(b amount) amount {
	lo, borrow := bits.Sub64(a.lo, b.lo, 0)
	return amount{hi: a.hi - b.hi - int64(borrow), lo: lo}
}

func (a amount) abs() amount {
	if a.hi < 0 {
		return amount{}.sub(a)
	}
	return a
}

func (a amount) cmp(b amount) int {
	switch {
	case a.hi < b.hi || a.hi == b.hi && a.lo < b.lo:
		return -1
	case a == b:
		return 0
	default:
		return 1
	}
}

func (a amount) asFloat64() float64 {
	magnitude := a.abs()
	value := math.Ldexp(float64(magnitude.hi), 64) + float64(magnitude.lo)
	if a.hi < 0 {
		return -value
	}
	return value
}

func (a amount) String() string {
	if a == units(int64(a.lo)) {
		return strconv.FormatInt(int64(a.lo), 10)
	}
	magnitude := a.abs()
	var value, low big.Int
	value.SetInt64(magnitude.hi)
	value.Lsh(&value, 64)
	low.SetUint64(magnitude.lo)
	value.Add(&value, &low)
	if a.hi < 0 {
		value.Neg(&value)
	}
	return value.String()
}
