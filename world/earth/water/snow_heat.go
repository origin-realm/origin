package water

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	snowDensityKgM3  = 300 // fixed representative settled-snow density, not a reconstruction
	snowHeatCapacity = 2050
	// Bulk conductivity from Sturm et al. (1997) at the stated density:
	// https://doi.org/10.3189/S0022143000002781
	snowConductanceWmK = 0.12597

	// Same per-m² active-layer capacities as the HeatV1 geometry. Land and
	// non-land parts of the fixed-ice surface use disjoint areas.
	soilHeatCapacityM2     = 1_800_000
	fixedIceHeatCapacityM2 = 917 * snowHeatCapacity
)

// conditionSnow exchanges only sensible heat between a snow stock and the
// supporting surface, and returns the signed surface credit (the exact
// opposite of the snow credit). A newly deposited stock starts at the
// reference melting temperature; its cold content is never stamped from
// the surface temperature without a matching surface credit.
func conditionSnow(stock IceStock, surfaceMK int32, surfaceArea, surfaceCapacityM2, cellArea int64, cooling model.Energy) (IceStock, model.Energy, error) {
	if cellArea <= 0 || surfaceArea < 0 || surfaceArea > cellArea ||
		cooling.Jm2 < 0 || cooling.RemJ < 0 || cooling.RemJ >= cellArea ||
		stock.MassKg < 0 || stock.Sensible.Jm2 > 0 ||
		(stock.Sensible.Jm2 == 0 && stock.Sensible.RemJ != 0) ||
		stock.Sensible.RemJ < 0 || stock.Sensible.RemJ >= cellArea {
		return IceStock{}, model.Energy{}, fmt.Errorf("water: invalid snow heat input")
	}
	if stock.MassKg == 0 {
		if stock.Sensible != (model.Energy{}) {
			return IceStock{}, model.Energy{}, fmt.Errorf("water: empty snow retained sensible heat")
		}
		return stock, model.Energy{}, nil
	}
	if surfaceArea == 0 || surfaceCapacityM2 <= 0 || surfaceMK <= 0 {
		return IceStock{}, model.Energy{}, fmt.Errorf("water: active snow has no thermal support")
	}
	snowCapacity := float64(stock.MassKg) * snowHeatCapacity
	surfaceCapacity := float64(surfaceArea) * float64(surfaceCapacityM2)
	coldJ := math.FMA(float64(stock.Sensible.Jm2), float64(cellArea), float64(stock.Sensible.RemJ))
	snowTemperature := float64(freshwaterFreezeMK)/1000 + coldJ/snowCapacity
	if snowTemperature <= 0 {
		return IceStock{}, model.Energy{}, fmt.Errorf("water: nonpositive snow temperature")
	}
	snowDepth := float64(stock.MassKg) / (snowDensityKgM3 * float64(surfaceArea))
	conductance := snowConductanceWmK * float64(surfaceArea) / snowDepth
	// One backward-Euler step for two finite heat capacities linked by k A/h.
	// The temperatures approach, but cannot cross, their joint equilibrium.
	difference := float64(surfaceMK)/1000 - snowTemperature
	transferJ := difference / (1/(conductance*float64(secondsInDay)) + 1/snowCapacity + 1/surfaceCapacity)
	magnitude, err := thermalEnergy(math.Abs(transferJ), cellArea)
	if err != nil {
		return IceStock{}, model.Energy{}, err
	}
	if transferJ > 0 {
		// Stop warming when the snow reaches the phase reference or the
		// supporting surface's heat window is exhausted. Phase change is
		// settled separately from the remaining surface heat.
		magnitude = minThermalEnergy(magnitude, minThermalEnergy(cooling, negate(stock.Sensible, cellArea)))
	} else {
		magnitude = negate(magnitude, cellArea)
	}
	stock.Sensible, err = model.AddEnergy(stock.Sensible, magnitude, cellArea)
	if err != nil {
		return IceStock{}, model.Energy{}, err
	}
	return stock, negate(magnitude, cellArea), nil
}

func minThermalEnergy(a, b model.Energy) model.Energy {
	if a.Jm2 < b.Jm2 || (a.Jm2 == b.Jm2 && a.RemJ < b.RemJ) {
		return a
	}
	return b
}

// Quantize the computed physical transfer toward zero once; the same exact
// integer is used at both endpoints, including its whole-cell remainder.
func thermalEnergy(joules float64, area int64) (model.Energy, error) {
	density := joules / float64(area)
	base := math.Floor(density)
	if math.IsNaN(base) || base < 0 || base >= float64(math.MaxInt64) {
		return model.Energy{}, fmt.Errorf("water: snow thermal transfer out of range")
	}
	remainder := min(area-1, int64((density-base)*float64(area)))
	return model.Energy{Jm2: int64(base), RemJ: remainder}, nil
}
