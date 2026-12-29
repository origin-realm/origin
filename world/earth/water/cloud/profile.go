// Package cloud supplies an explicitly idealized saturation profile. It is not
// a recovered vertical temperature/humidity sounding or a cloud radiation model.
package cloud

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	MinSupportedAirK = 123
	MaxSupportedAirK = 332 // exclusive; the Murphy–Koop liquid fit is used below 332 K

	// ProfileID is a recipe marker, not a claim of observational validation.
	ProfileID = "exp8400-lapse6p5-top190-mk2005-mixed15-p96/v1"

	pressureLayers       = 96
	gravityMPerS2        = 9.80665
	pressureScaleHeightM = 8400.0
	lapseKPerM           = 0.0065
	topTemperatureK      = 190.0
	iceOnlyBelowK        = 258.15
	liquidOnlyAboveK     = 273.15
	epsilonWaterDryAir   = 0.622
)

// ColumnGeometry uses the same full-cell area, hydrostatic p/g reference mass
// and sensible heat capacity convention as the existing heat column. Air energy
// is absolute sensible enthalpy (capacity times Kelvin), not a Celsius anomaly.
type ColumnGeometry struct {
	AreaM2               int64
	SurfacePressurePa    float64
	SensibleCapacityJm2K float64
}

// AirTemperatureK interprets the exact cell heat store without changing it.
// The modeled effective column/near-surface temperature does not determine a
// unique real vertical profile; CapacityKg adds its own fixed profile assumption.
func AirTemperatureK(g ColumnGeometry, air model.Energy) (float64, error) {
	if g.AreaM2 <= 0 || !positiveFinite(g.SurfacePressurePa) || !positiveFinite(g.SensibleCapacityJm2K) {
		return 0, fmt.Errorf("cloud profile: invalid area, pressure or sensible capacity")
	}
	if air.RemJ < 0 || air.RemJ >= g.AreaM2 {
		return 0, fmt.Errorf("cloud profile: noncanonical air energy remainder")
	}
	heatJm2 := float64(air.Jm2) + float64(air.RemJ)/float64(g.AreaM2)
	temperature := heatJm2 / g.SensibleCapacityJm2K
	if !positiveFinite(temperature) {
		return 0, fmt.Errorf("cloud profile: nonpositive or nonfinite air temperature %g K", temperature)
	}
	return temperature, nil
}

// CapacityKg integrates q_sat dp/g over fixed pressure midpoints and returns a
// nonnegative whole-cell kilogram allowance, rounded down once. It does not
// condense vapor, heat air, prescribe precipitation or mutate any reservoir.
//
// Profile assumptions: p(z)=p_surface*exp(-z/8400m), a 6.5 K/km lapse rate,
// then an isothermal 190 K top. A surface colder than 190 K has no warmer layer.
// These are diagnostic closures, not an exact moist hydrostatic sounding.
// The definition W=(1/g) integral q dp and mass/enthalpy saturation adjustment
// are separate: ECMWF IFS Physical Processes, chapter 12, sections 12.7–12.10.
// https://www.ecmwf.int/sites/default/files/2023-06/Part-IV-Physical-Processes.pdf
func CapacityKg(g ColumnGeometry, air model.Energy) (int64, error) {
	surfaceK, err := AirTemperatureK(g, air)
	if err != nil {
		return 0, err
	}
	if surfaceK < MinSupportedAirK || surfaceK >= MaxSupportedAirK {
		return 0, fmt.Errorf("cloud profile: air temperature %g K outside saturation support [%d,%d)", surfaceK, MinSupportedAirK, MaxSupportedAirK)
	}
	var sum, correction float64
	for layer := 0; layer < pressureLayers; layer++ {
		fraction := (float64(layer) + 0.5) / pressureLayers
		pressure := g.SurfacePressurePa * fraction
		height := -pressureScaleHeightM * math.Log(fraction)
		temperature := max(surfaceK-lapseKPerM*height, min(topTemperatureK, surfaceK))
		saturated, err := saturationSpecificHumidity(temperature, pressure)
		if err != nil {
			return 0, fmt.Errorf("cloud profile: pressure layer %d: %w", layer, err)
		}
		// Compensated summation makes quadrature order explicit and minimizes
		// loss of small upper-layer contributions before the final kg rounding.
		increment := saturated - correction
		next := sum + increment
		correction = (next - sum) - increment
		sum = next
	}
	columnKgM2 := sum * (g.SurfacePressurePa / pressureLayers) / gravityMPerS2
	massKg := columnKgM2 * float64(g.AreaM2)
	if !finite(massKg) || massKg < 0 || massKg >= float64(uint64(1)<<63) {
		return 0, fmt.Errorf("cloud profile: saturation capacity exceeds whole-kg representation")
	}
	return int64(math.Floor(massKg)), nil
}

// The A1 mixed-phase closure smoothly blends saturation vapor pressure from
// ice below -15°C to liquid water at 0°C. Smoothstep has zero derivative at
// both endpoints; its weights are an authored closure, not cloud observations.
func liquidFraction(temperatureK float64) float64 {
	x := (temperatureK - iceOnlyBelowK) / (liquidOnlyAboveK - iceOnlyBelowK)
	x = max(0, min(1, x))
	return x * x * (3 - 2*x)
}

func saturationSpecificHumidity(temperatureK, pressurePa float64) (float64, error) {
	if !finite(temperatureK) || temperatureK < MinSupportedAirK || temperatureK >= MaxSupportedAirK || !positiveFinite(pressurePa) {
		return 0, fmt.Errorf("invalid saturation temperature or pressure")
	}
	vaporPressure := saturationPressurePa(temperatureK)
	// Saturation with a remaining dry-air constituent requires e_s < p.
	// Do not silently clip a boiling/all-vapor state to q=1.
	if !positiveFinite(vaporPressure) || vaporPressure >= pressurePa {
		return 0, fmt.Errorf("saturation vapor pressure %g Pa is not below total pressure %g Pa", vaporPressure, pressurePa)
	}
	specificHumidity := epsilonWaterDryAir * vaporPressure / (pressurePa - (1-epsilonWaterDryAir)*vaporPressure)
	if !positiveFinite(specificHumidity) || specificHumidity >= 1 {
		return 0, fmt.Errorf("nonphysical saturated specific humidity %g", specificHumidity)
	}
	return specificHumidity, nil
}

// Murphy and Koop (2005), equations 7 (ice) and 10 (liquid); Kelvin and Pa.
// https://doi.org/10.1256/qj.04.94
// Formulas independently listed by NCAR EOL:
// https://www.eol.ucar.edu/data-software/conventions-and-standards/water-vapor-pressure-formulations
func saturationPressurePa(temperatureK float64) float64 {
	logTemperature := math.Log(temperatureK)
	iceLogPa := 9.550426 - 5723.265/temperatureK + 3.53068*logTemperature - 0.00728332*temperatureK
	if temperatureK <= iceOnlyBelowK {
		return math.Exp(iceLogPa)
	}
	waterLogPa := 54.842763 - 6763.22/temperatureK - 4.21*logTemperature + 0.000367*temperatureK +
		math.Tanh(0.0415*(temperatureK-218.8))*(53.878-1331.22/temperatureK-9.44523*logTemperature+0.014025*temperatureK)
	if temperatureK >= liquidOnlyAboveK {
		return math.Exp(waterLogPa)
	}
	weight := liquidFraction(temperatureK)
	return (1-weight)*math.Exp(iceLogPa) + weight*math.Exp(waterLogPa)
}

func positiveFinite(value float64) bool { return value > 0 && finite(value) }

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
