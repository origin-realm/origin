package model

import (
	"errors"
	"math"
	"math/bits"
)

var errEnergyRange = errors.New("earth: energy exceeds the cell representation")
var errEnergyShape = errors.New("earth: nonpositive area or noncanonical energy remainder")

func EnergyFromJm2(jm2 int64) Energy {
	return Energy{Jm2: jm2}
}

// EnergyProduct converts a signed product in joules to a cell's normalized
// energy representation without requiring that the product fit in an int64.
func EnergyProduct(mass, factor, area int64) (Energy, error) {
	if area <= 0 {
		return Energy{}, errEnergyShape
	}
	high, low := bits.Mul64(abs(mass), abs(factor))
	if high >= uint64(area) {
		return Energy{}, errEnergyRange
	}
	quotient, remainder := bits.Div64(high, low, uint64(area))
	if (mass < 0) == (factor < 0) {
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

// AddEnergy adds energies in the same cell and carries the whole-cell
// remainder into the area-normalized quotient.
func AddEnergy(left, right Energy, area int64) (Energy, error) {
	if area <= 0 || !validRemainder(left, area) || !validRemainder(right, area) {
		return Energy{}, errEnergyShape
	}
	x, y := left.Jm2, right.Jm2
	var remainder int64
	if left.RemJ >= area-right.RemJ {
		remainder = left.RemJ - (area - right.RemJ)
		switch {
		case x < math.MaxInt64:
			x++
		case y < math.MaxInt64:
			y++
		default:
			return Energy{}, errEnergyRange
		}
	} else {
		remainder = left.RemJ + right.RemJ
	}
	if (y > 0 && x > math.MaxInt64-y) || (y < 0 && x < math.MinInt64-y) {
		return Energy{}, errEnergyRange
	}
	return Energy{Jm2: x + y, RemJ: remainder}, nil
}

// MassFromEnergy bounds the nonnegative number of kilograms that can undergo
// a process requiring factor joules per kilogram.
func MassFromEnergy(energy Energy, factor, area int64) (int64, error) {
	if area <= 0 || !validRemainder(energy, area) {
		return 0, errEnergyShape
	}
	if energy.Jm2 < 0 || factor <= 0 {
		return 0, errors.New("earth: mass conversion needs a nonnegative energy and positive joules per kilogram")
	}
	high, low := bits.Mul64(uint64(energy.Jm2), uint64(area))
	low, carry := bits.Add64(low, uint64(energy.RemJ), 0)
	high += carry
	if high >= uint64(factor) {
		return 0, errEnergyRange
	}
	quotient, _ := bits.Div64(high, low, uint64(factor))
	if quotient > math.MaxInt64 {
		return 0, errEnergyRange
	}
	return int64(quotient), nil
}

func validRemainder(energy Energy, area int64) bool {
	return energy.RemJ >= 0 && energy.RemJ < area
}

func abs(v int64) uint64 {
	if v < 0 {
		return -uint64(v)
	}
	return uint64(v)
}
