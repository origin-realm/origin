package column

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
)

// GrayRadiationReport is a radiative budget at a fixed column snapshot, not a
// change to its stocks. StartS and EndS bound the interval in state elapsed
// seconds; the fluxes are evaluated at StartS and held constant.
type GrayRadiationReport struct {
	StartS, EndS int64
	// Flux contains interface longwave fluxes and the model's top-boundary
	// balance, in W/m². NetTOAWPerM2 credits the supplied surface absorption
	// against outgoing longwave; it is not an estimate of physical TOA flux.
	Flux GrayFlux
	// AirNetJ is the net radiative gain of each air layer, bottom first, in J.
	AirNetJ []float64
	// SurfaceNetJ is the net gain at the surface boundary in J, before any
	// allocation to material or phase.
	SurfaceNetJ float64
	// SpaceNetJ is the exterior's net gain in J: outgoing longwave less the
	// prescribed shortwave absorbed at the surface. It is the model's
	// exterior bookkeeping, not a measurement of the TOA shortwave budget.
	SpaceNetJ float64
	// ClosureJ is the sum of surface, air and exterior gains in J. Rounding
	// can leave a nonzero residual.
	ClosureJ float64
}

// DiagnoseGrayRadiation evaluates the Frierson gray scaffold for a valid open
// ocean, land or ice State without advancing or mutating it. Latitude
// (radians, from -π/2 to π/2) sets the longwave optical depth. The caller
// supplies nonnegative shortwave already absorbed at the surface in W/m²,
// after reflection and unabsorbed transmission, not incoming TOA irradiance.
// Zero is valid; there is no default shortwave. The duration must be positive,
// the end time must fit in int64, and the energy budget must be finite.
//
// The surface gain is unpartitioned. This diagnostic does not predict warming
// or melting and does not change the ocean-only GrayAquaplanet experiment.
func DiagnoseGrayRadiation(s State, seconds int64, latitudeRad, netAbsorbedShortwaveWPerM2 float64) (GrayRadiationReport, error) {
	if err := s.validate(); err != nil {
		return GrayRadiationReport{}, err
	}
	if s.Ground.Kind == "closed" {
		return GrayRadiationReport{}, fmt.Errorf("gray radiation diagnosis requires an open surface")
	}
	if seconds <= 0 || s.ElapsedS > math.MaxInt64-seconds {
		return GrayRadiationReport{}, fmt.Errorf("invalid gray radiation interval %d s", seconds)
	}
	if !finite(latitudeRad) || math.Abs(latitudeRad) > math.Pi/2 {
		return GrayRadiationReport{}, fmt.Errorf("invalid gray radiation latitude")
	}
	if !finite(netAbsorbedShortwaveWPerM2) || netAbsorbedShortwaveWPerM2 < 0 {
		return GrayRadiationReport{}, fmt.Errorf("invalid net absorbed surface shortwave")
	}

	scale := s.AreaM2 * float64(seconds)
	shortwaveJ := netAbsorbedShortwaveWPerM2 * scale
	if !finite(scale) || !finite(shortwaveJ) {
		return GrayRadiationReport{}, fmt.Errorf("gray radiation interval or shortwave energy is out of range")
	}

	sin, _ := nearest.Sincos(latitudeRad)
	up, down := grayLongwave(s.Layers, s.Ground.SkinK, sin*sin, func(i int) float64 {
		return s.Layers[i].TemperatureK()
	})
	airNetJ := make([]float64, len(s.Layers))
	lowerJ := (up[0] - down[0]) * scale
	surfaceNetJ := shortwaveJ - lowerJ
	var airTotalJ float64
	for i := range airNetJ {
		upperJ := (up[i+1] - down[i+1]) * scale
		gainJ := lowerJ - upperJ
		if !finite(gainJ) {
			return GrayRadiationReport{}, fmt.Errorf("gray radiation energy is out of range at layer %d", i)
		}
		airNetJ[i] = gainJ
		airTotalJ += gainJ
		lowerJ = upperJ
	}
	spaceNetJ := lowerJ - shortwaveJ
	closureJ := (surfaceNetJ + spaceNetJ) + airTotalJ
	if !finite(surfaceNetJ) || !finite(spaceNetJ) || !finite(closureJ) {
		return GrayRadiationReport{}, fmt.Errorf("gray radiation energy budget is out of range")
	}

	return GrayRadiationReport{
		StartS: s.ElapsedS,
		EndS:   s.ElapsedS + seconds,
		Flux: GrayFlux{
			UpWPerM2:        up,
			DownWPerM2:      down,
			NetTOAWPerM2:    netAbsorbedShortwaveWPerM2 - up[len(s.Layers)],
			ShortwaveWPerM2: netAbsorbedShortwaveWPerM2,
		},
		AirNetJ:     airNetJ,
		SurfaceNetJ: surfaceNetJ,
		SpaceNetJ:   spaceNetJ,
		ClosureJ:    closureJ,
	}, nil
}
