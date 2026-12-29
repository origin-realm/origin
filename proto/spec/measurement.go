package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
)

// Measurement is a sealed writing of a quantity: an integer, where the
// decimal point falls, and a unit. 288.150 K is digits 288150, position 3,
// unit kelvin. 288.15 K is digits 28815, position 2. Those are two records.
// Precision decides identity. It does not decide arithmetic truth.
//
// The quantity is digits * 10^(-position). A negative position places the
// decimal point to the right of the digits, so 3.828e26 is digits 3828 at
// position -23.
//
// Compare judges the quantity. CanonicalBytes seals the writing. These are
// the conditions, and every unmet one refuses; none is skipped silently:
//
//  1. 288.150 K and 288.15 K are two different records: their canonical
//     bytes differ and their digests differ.
//  2. The same two compare equal when a law asks.
//  3. 10.0 is greater than 9.0. Lexicographic string comparison must not
//     survive on this path.
//  4. Two values whose exact rescaling would overflow the integer type
//     are refused by that name. Never a silently wrong comparison.
//  5. Two values in different units are refused rather than converted.
//  6. A computer float, 66.00 written as a JSON number, remains refused
//     by the canonical encoder.
//  7. Negative exponents, a zero, and a value at each end of the
//     sixty-order span all seal, and round-trip through the encoder
//     unchanged.
//  8. The same quantity written with the same digits and position twice
//     is one record, one digest.
//
// A measurement is a canonical value, not a declaration class. Uncertainty
// is not a field.
type Measurement struct {
	Digits   int64  `json:"digits"`
	Position int64  `json:"position"`
	Unit     string `json:"unit"`
}

// ErrMeasurementOverflow is the named refusal when aligning two writings
// onto one scale would exceed the signed 64-bit integer type.
var ErrMeasurementOverflow = errors.New("measurement comparison overflows the integer type")

// Compare judges two writings as quantities. Precision is identity of each
// record; it is not consulted except as that record's scale. Every unmet
// condition refuses; none is skipped silently.
func (left Measurement) Compare(right Measurement) (int, error) {
	if left.Unit != right.Unit {
		return 0, fmt.Errorf("measurement comparison refuses different units %q and %q", left.Unit, right.Unit)
	}
	if left.Position == right.Position {
		return compareInt64(left.Digits, right.Digits), nil
	}
	var alignedLeft, alignedRight int64
	var err error
	if left.Position > right.Position {
		alignedLeft = left.Digits
		alignedRight, err = scaleDigits(right.Digits, left.Position, right.Position)
	} else {
		alignedRight = right.Digits
		alignedLeft, err = scaleDigits(left.Digits, right.Position, left.Position)
	}
	if err != nil {
		return 0, err
	}
	return compareInt64(alignedLeft, alignedRight), nil
}

func compareInt64(left, right int64) int {
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	default:
		return 0
	}
}

const maxDecimalShift = 18

func scaleDigits(digits, finePosition, coarsePosition int64) (int64, error) {
	if digits == 0 {
		return 0, nil
	}
	if finePosition <= coarsePosition {
		return 0, ErrMeasurementOverflow
	}
	var shift int64
	if coarsePosition > math.MaxInt64-maxDecimalShift {
		shift = finePosition - coarsePosition
	} else if finePosition > coarsePosition+maxDecimalShift {
		return 0, ErrMeasurementOverflow
	} else {
		shift = finePosition - coarsePosition
	}
	if shift < 0 || shift > maxDecimalShift {
		return 0, ErrMeasurementOverflow
	}
	return mulInt64Exact(digits, int64PowersOfTen[shift])
}

var int64PowersOfTen = [...]int64{
	1,
	10,
	100,
	1000,
	10000,
	100000,
	1000000,
	10000000,
	100000000,
	1000000000,
	10000000000,
	100000000000,
	1000000000000,
	10000000000000,
	100000000000000,
	1000000000000000,
	10000000000000000,
	100000000000000000,
	1000000000000000000,
}

func mulInt64Exact(a, b int64) (int64, error) {
	if a == 0 || b == 0 {
		return 0, nil
	}
	negative := (a < 0) != (b < 0)
	hi, lo := bits.Mul64(absUint64(a), absUint64(b))
	if hi != 0 {
		return 0, ErrMeasurementOverflow
	}
	if negative {
		if lo > 1<<63 {
			return 0, ErrMeasurementOverflow
		}
		if lo == 1<<63 {
			return math.MinInt64, nil
		}
		return -int64(lo), nil
	}
	if lo > uint64(math.MaxInt64) {
		return 0, ErrMeasurementOverflow
	}
	return int64(lo), nil
}

func absUint64(v int64) uint64 {
	if v >= 0 {
		return uint64(v)
	}
	return uint64(^v) + 1
}

// AsMeasurement recovers a measurement from a canonical value: the typed
// writing, the encoder's ordered object, or a three-key map. Anything else
// is not a measurement.
func AsMeasurement(value any) (Measurement, bool) {
	switch typed := value.(type) {
	case Measurement:
		return typed, true
	case *Measurement:
		if typed == nil {
			return Measurement{}, false
		}
		return *typed, true
	case map[string]any:
		return measurementFromMap(typed)
	case orderedObject:
		if len(typed) != 3 {
			return Measurement{}, false
		}
		entries := make(map[string]any, 3)
		for _, entry := range typed {
			if _, duplicated := entries[entry.key]; duplicated {
				return Measurement{}, false
			}
			entries[entry.key] = entry.value
		}
		return measurementFromMap(entries)
	default:
		return Measurement{}, false
	}
}

func measurementFromMap(entries map[string]any) (Measurement, bool) {
	if len(entries) != 3 {
		return Measurement{}, false
	}
	digits, ok := int64Scalar(entries["digits"])
	if !ok {
		return Measurement{}, false
	}
	position, ok := int64Scalar(entries["position"])
	if !ok {
		return Measurement{}, false
	}
	unit, ok := entries["unit"].(string)
	if !ok {
		return Measurement{}, false
	}
	return Measurement{Digits: digits, Position: position, Unit: unit}, true
}

func int64Scalar(value any) (int64, bool) {
	switch n := value.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case uint64:
		// JSON recovery treats an unsigned value in the signed range as int64.
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case json.Number:
		parsed, err := n.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}
