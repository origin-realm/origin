package dyn

import (
	"errors"
	"fmt"
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
)

// EarthDryContract identifies the constants, units and rotation convention for
// the Earth dry-cell interface. It does not identify an HS94 configuration.
type EarthDryContract struct {
	Version      string
	SourceSHA256 string
	Units        string
	ClockVersion string
}

// EarthDryV1 returns the locked identity of Shared Earth Quantities v1. Its fingerprint
// covers the source document without the first (lock notice) line.
func EarthDryV1() EarthDryContract {
	return EarthDryContract{
		Version:      "v1",
		SourceSHA256: "22c8a8a38b4558fd541772b1e411859e9944311cb2873c34795fcddb24b806da",
		Units:        "SI",
		ClockVersion: "efaf4c00",
	}
}

// This local subset is pinned to the Earth v1 source, not the HS94 constants.
const (
	earthDryRadiusM             = 6371008.4
	earthDryGravityMS2          = 9.80665
	earthDryReferencePressurePa = 101325.0
	earthDryMolarGasConstant    = 8.31446261815324 // J/(mol·K)
	earthDryMolarMassKgPerMol   = 0.02896546
	earthDryGasConstant         = earthDryMolarGasConstant / earthDryMolarMassKgPerMol // J/(kg·K)
	earthDryCP                  = 3.5 * earthDryGasConstant                            // J/(kg·K)
	earthDryOmegaRadPerSecond   = 2 * math.Pi * 366 / (365 * 86400)
)

// EarthDryCellInput specifies the bounds and sampled state of one spherical
// latitude-longitude cell in a dry pressure layer. LongitudeWidthRad is a
// positive eastward span even across the date line, up to one full turn.
// PressurePa is the actual sample pressure, inside the layer (edges included).
type EarthDryCellInput struct {
	SouthLatRad, NorthLatRad float64
	LongitudeWidthRad        float64
	TopPressurePa            float64
	BottomPressurePa         float64
	PressurePa               float64
	TemperatureK             float64
}

// EarthDryCellMetrics holds the dry preparation results in SI. DryMassKg is
// the computed hydrostatic layer mass, not rounded or posted to any ledger.
type EarthDryCellMetrics struct {
	AreaM2                float64
	CoriolisPerSecond     float64
	DryMassKg             float64
	DensityKgM3           float64
	PotentialTemperatureK float64
}

// PrepareEarthDryCell computes geometry at the latitude midpoint and dry
// thermodynamics at the supplied actual pressure and temperature. It accepts
// only EarthDryV1 and does not step a model or create a checkpoint.
func PrepareEarthDryCell(contract EarthDryContract, in EarthDryCellInput) (EarthDryCellMetrics, error) {
	want := EarthDryV1()
	switch {
	case contract.Version != want.Version:
		return EarthDryCellMetrics{}, fmt.Errorf("Earth dry cell: version %q, want %q", contract.Version, want.Version)
	case contract.SourceSHA256 != want.SourceSHA256:
		return EarthDryCellMetrics{}, fmt.Errorf("Earth dry cell: source SHA-256 %q, want %q", contract.SourceSHA256, want.SourceSHA256)
	case contract.Units != want.Units:
		return EarthDryCellMetrics{}, fmt.Errorf("Earth dry cell: units %q, want %q", contract.Units, want.Units)
	case contract.ClockVersion != want.ClockVersion:
		return EarthDryCellMetrics{}, fmt.Errorf("Earth dry cell: clock version %q, want %q", contract.ClockVersion, want.ClockVersion)
	}

	for _, value := range [...]float64{
		in.SouthLatRad, in.NorthLatRad, in.LongitudeWidthRad,
		in.TopPressurePa, in.BottomPressurePa, in.PressurePa, in.TemperatureK,
	} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return EarthDryCellMetrics{}, errors.New("Earth dry cell: all inputs must be finite")
		}
	}
	if in.SouthLatRad < -math.Pi/2 || in.NorthLatRad > math.Pi/2 || in.SouthLatRad >= in.NorthLatRad {
		return EarthDryCellMetrics{}, errors.New("Earth dry cell: latitude bounds must satisfy -π/2 ≤ south < north ≤ π/2 radians")
	}
	if in.LongitudeWidthRad <= 0 || in.LongitudeWidthRad > 2*math.Pi {
		return EarthDryCellMetrics{}, errors.New("Earth dry cell: longitude width must be in (0, 2π] radians")
	}
	if in.TopPressurePa < 0 || in.BottomPressurePa <= in.TopPressurePa {
		return EarthDryCellMetrics{}, errors.New("Earth dry cell: layer pressures must satisfy 0 ≤ top < bottom Pa")
	}
	if in.PressurePa <= 0 || in.PressurePa < in.TopPressurePa || in.PressurePa > in.BottomPressurePa {
		return EarthDryCellMetrics{}, errors.New("Earth dry cell: actual pressure must be positive and within the layer in Pa")
	}
	if in.TemperatureK <= 0 {
		return EarthDryCellMetrics{}, errors.New("Earth dry cell: temperature must be positive in K")
	}

	halfSpan := float64((in.NorthLatRad - in.SouthLatRad) * 0.5)
	midLatitude := (in.SouthLatRad + in.NorthLatRad) * 0.5
	// sin(north) - sin(south) = 2 cos(midLatitude) sin(halfSpan).
	// Compute cos(midLatitude) via distance from the closer pole: forming
	// the midpoint first can round it to the pole for a very narrow cap.
	polewardEdge := max(math.Abs(in.SouthLatRad), math.Abs(in.NorthLatRad))
	midDistanceToPole := (math.Pi/2 - polewardEdge) + halfSpan
	deltaSin := 2 * nearest.Sin(midDistanceToPole) * nearest.Sin(halfSpan)
	area := earthDryRadiusM * earthDryRadiusM * in.LongitudeWidthRad * deltaSin
	metrics := EarthDryCellMetrics{
		AreaM2:                area,
		CoriolisPerSecond:     (2 * earthDryOmegaRadPerSecond) * nearest.Sin(midLatitude),
		DryMassKg:             area * ((in.BottomPressurePa - in.TopPressurePa) / earthDryGravityMS2),
		DensityKgM3:           in.PressurePa / (earthDryGasConstant * in.TemperatureK),
		PotentialTemperatureK: in.TemperatureK * nearest.Pow(earthDryReferencePressurePa/in.PressurePa, earthDryGasConstant/earthDryCP),
	}
	for _, value := range [...]float64{metrics.AreaM2, metrics.DryMassKg, metrics.DensityKgM3, metrics.PotentialTemperatureK} {
		if !(value > 0) || math.IsInf(value, 0) {
			return EarthDryCellMetrics{}, errors.New("Earth dry cell: could not compute positive finite dry metrics")
		}
	}
	return metrics, nil
}
