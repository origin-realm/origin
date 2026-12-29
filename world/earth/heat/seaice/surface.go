// Package seaice solves a zero-layer ice/snow surface balance. It does not
// store ice sensible heat, alter a water inventory, or apply phase energy to
// an ocean heat store. The caller settles the returned Stefan flux exactly
// once against its ice/liquid reservoirs.
package seaice

import (
	"fmt"
	"math"
)

const stefanBoltzmann = 5.670374419e-8

// Parameters are explicit so a recipe can bind them into its identity. The
// reference set is not calibrated against the supplied climate temperature.
type Parameters struct {
	IceConductivityWMK  float64
	SnowConductivityWMK float64
	IceEmissivity       float64
	WaterEmissivity     float64
	BulkTransfer        float64
	AirCpJPerKgK        float64
	SurfaceMeltingK     float64
}

// ReferenceParameters follows CLIMBER-X Table C1 for conductivities and ice
// emissivity. Bulk transfer and air cp retain the V1 column's neutral values.
// The zero-layer structure follows Semtner (1976), Appendix.
func ReferenceParameters() Parameters {
	return Parameters{
		IceConductivityWMK: 2.2, SnowConductivityWMK: 0.3,
		IceEmissivity: 0.99, WaterEmissivity: 0.98,
		BulkTransfer: 0.0012, AirCpJPerKgK: 1004, SurfaceMeltingK: 273.15,
	}
}

// Input fluxes are per square metre of the named ice or water tile, not the
// entire mixed grid cell. Positive latent heat and ocean heat are upward.
// LatentUpWM2 must be the actually settled sublimation/deposition heat, not an
// unlimited monthly evaporation request. OceanUpWM2 must likewise be payable
// by the mixed layer; this kernel does not invent a deep-ocean heat source.
type Input struct {
	AirK, WaterK, FreezingK float64
	AirDensityKgM3, WindMS  float64
	ShortwaveDownWM2        float64
	LongwaveDownWM2         float64
	Albedo                  float64
	LatentUpWM2             float64
	OceanUpWM2              float64
	IceThicknessM           float64
	SnowThicknessM          float64
}

// Flux describes an exposed surface. ConductionUpWM2 is positive from the
// ice base to its skin. BasalFreezeWM2 is positive latent heat released by
// freezing at the bottom, and negative for bottom melt. SurfaceMeltWM2 is
// nonnegative energy consumed by surface melt. No phase transfer is applied
// to an ocean sensible store here.
type Flux struct {
	SkinK                  float64
	AbsorbedShortwaveWM2   float64
	AbsorbedLongwaveWM2    float64
	OutgoingLongwaveWM2    float64
	SensibleUpWM2          float64
	LatentUpWM2            float64
	ConductionUpWM2        float64
	OceanUpWM2             float64
	SurfaceMeltWM2         float64
	BasalFreezeWM2         float64
	SurfaceBalanceErrorWM2 float64
}

// NetAtmosphericWM2 is energy entering the surface from the atmosphere/Sun.
// A cold zero-layer surface has NetAtmospheric + ConductionUp = 0.
func (f Flux) NetAtmosphericWM2() float64 {
	return f.AbsorbedShortwaveWM2 + f.AbsorbedLongwaveWM2 - f.OutgoingLongwaveWM2 - f.SensibleUpWM2 - f.LatentUpWM2
}

// Ice solves the monotone nonlinear surface energy balance, including the
// full Stefan-Boltzmann emission rather than a time-step-dependent linear
// expansion. The surface is capped at fresh-ice melting; the ocean/ice base
// remains at the caller's salinity-dependent freezing temperature.
func Ice(in Input, p Parameters) (Flux, error) {
	if err := validate(in, p); err != nil {
		return Flux{}, err
	}
	if in.IceThicknessM <= 0 {
		return Flux{}, fmt.Errorf("seaice: an ice tile needs positive ice thickness")
	}
	resistance := in.IceThicknessM/p.IceConductivityWMK + in.SnowThicknessM/p.SnowConductivityWMK
	conductance := 1 / resistance
	if !finite(conductance) || conductance <= 0 {
		return Flux{}, fmt.Errorf("seaice: ice/snow resistance is outside the supported range")
	}
	residual := func(skinK float64) float64 {
		f := surfaceFlux(in, p, skinK, p.IceEmissivity)
		return f.NetAtmosphericWM2() + conductance*(in.FreezingK-skinK)
	}
	upper := p.SurfaceMeltingK
	if residual(upper) >= 0 {
		f := surfaceFlux(in, p, upper, p.IceEmissivity)
		f.ConductionUpWM2 = conductance * (in.FreezingK - upper)
		f.SurfaceMeltWM2 = f.NetAtmosphericWM2() + f.ConductionUpWM2
		f.OceanUpWM2 = in.OceanUpWM2
		f.BasalFreezeWM2 = f.ConductionUpWM2 - f.OceanUpWM2
		return f, nil
	}
	lower := 0.0
	if residual(lower) <= 0 {
		return Flux{}, fmt.Errorf("seaice: surface forcing has no positive-temperature equilibrium")
	}
	// A fixed bisection count avoids a weather-dependent iteration limit.
	// The bracket is < 300 K, hence 60 iterations resolve well below 1 nK.
	for range 60 {
		middle := (lower + upper) / 2
		if residual(middle) > 0 {
			lower = middle
		} else {
			upper = middle
		}
	}
	f := surfaceFlux(in, p, (lower+upper)/2, p.IceEmissivity)
	f.ConductionUpWM2 = conductance * (in.FreezingK - f.SkinK)
	f.OceanUpWM2 = in.OceanUpWM2
	f.BasalFreezeWM2 = f.ConductionUpWM2 - f.OceanUpWM2
	f.SurfaceBalanceErrorWM2 = f.NetAtmosphericWM2() + f.ConductionUpWM2
	return f, nil
}

// Water restores the exposed-water boundary exactly: radiation and sensible
// exchange use WaterK, and their residual changes mixed-layer sensible heat.
// It does not make new ice. A separate water phase settlement may freeze a
// supercooled mixed layer against its actual energy deficit.
func Water(in Input, p Parameters) (Flux, error) {
	if err := validate(in, p); err != nil {
		return Flux{}, err
	}
	return surfaceFlux(in, p, in.WaterK, p.WaterEmissivity), nil
}

func surfaceFlux(in Input, p Parameters, skinK, emissivity float64) Flux {
	t2 := skinK * skinK
	return Flux{
		SkinK:                skinK,
		AbsorbedShortwaveWM2: (1 - in.Albedo) * in.ShortwaveDownWM2,
		AbsorbedLongwaveWM2:  emissivity * in.LongwaveDownWM2,
		OutgoingLongwaveWM2:  emissivity * stefanBoltzmann * t2 * t2,
		SensibleUpWM2:        in.AirDensityKgM3 * p.AirCpJPerKgK * p.BulkTransfer * in.WindMS * (skinK - in.AirK),
		LatentUpWM2:          in.LatentUpWM2,
	}
}

func validate(in Input, p Parameters) error {
	for _, x := range []float64{
		in.AirK, in.WaterK, in.FreezingK, in.AirDensityKgM3, in.WindMS,
		in.ShortwaveDownWM2, in.LongwaveDownWM2, in.Albedo, in.LatentUpWM2,
		in.OceanUpWM2, in.IceThicknessM, in.SnowThicknessM,
		p.IceConductivityWMK, p.SnowConductivityWMK, p.IceEmissivity,
		p.WaterEmissivity, p.BulkTransfer, p.AirCpJPerKgK, p.SurfaceMeltingK,
	} {
		if !finite(x) {
			return fmt.Errorf("seaice: nonfinite surface input or parameter")
		}
	}
	if in.AirK <= 0 || in.WaterK <= 0 || in.FreezingK <= 0 || in.FreezingK > p.SurfaceMeltingK ||
		in.AirDensityKgM3 <= 0 || in.WindMS < 0 || in.ShortwaveDownWM2 < 0 || in.LongwaveDownWM2 < 0 ||
		in.Albedo < 0 || in.Albedo > 1 || in.IceThicknessM < 0 || in.SnowThicknessM < 0 ||
		p.IceConductivityWMK <= 0 || p.SnowConductivityWMK <= 0 || p.IceEmissivity <= 0 || p.IceEmissivity > 1 ||
		p.WaterEmissivity <= 0 || p.WaterEmissivity > 1 || p.BulkTransfer < 0 || p.AirCpJPerKgK <= 0 ||
		p.SurfaceMeltingK <= 0 {
		return fmt.Errorf("seaice: invalid surface input or parameter")
	}
	return nil
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
