package seaice

import (
	"fmt"
	"math"
)

const (
	periodIceDensityKgM3 = 917.0
	periodFusionJPerKg   = 334_000.0
	fullCoverKgPerM2     = 900.0 // V1 coverage scale, not a maximum thickness.
)

// PeriodInput separates the geometry before paid surface exchange from the
// actual inventory available for the subsequent thermal phase settlement.
// AvailableIceKg is after reserving already-paid ice evaporation; OpeningIceKg
// determines the frozen period geometry only. Neither inventory is modified.
//
// IceLatentJ and OpenLatentJ are NONNEGATIVE whole-domain joules already paid
// for the entire period. They are not daily-average rates. Their per-surface
// rates are reconstructed for each candidate ice duration, so a shortened ice
// interval never silently discards previously paid ice sublimation energy.
// Input.LatentUpWM2 is ignored; these two paid integrals are authoritative.
type PeriodInput struct {
	Seconds                      int64
	ExposedSeaAreaM2             int64
	OpeningIceKg, AvailableIceKg int64
	AvailableLiquidKg            int64
	IceLatentJ, OpenLatentJ      float64
	Ice, OpenWater               Input
}

// PeriodFlux contains time-integrated joules per m² of exposed sea domain.
// IceSeconds is the duration for which the initial covered area persists;
// the remainder of the period is entirely open water after complete melt.
// Only the host may quantize and settle actual whole kilograms/wide joules.
type PeriodFlux struct {
	IceSeconds, InitialIceFraction  float64
	IceAreaSeconds, OpenAreaSeconds float64
	AbsorbedShortwaveJPerM2         float64
	AbsorbedLongwaveJPerM2          float64
	OutgoingLongwaveJPerM2          float64
	SensibleUpJPerM2                float64
	LatentUpJPerM2                  float64
	OceanSensibleJPerM2             float64
	SurfaceMeltJPerM2               float64
	BasalFreezeJPerM2               float64
	SurfaceBalanceErrorJPerM2       float64
	IceInventoryResidualKg          float64
	IceDepleted                     bool
	Ice, OpenWater                  Flux
}

// Period resolves the first complete-ice-melt event under frozen period
// meteorological/ocean drivers. Simultaneous surface melt and basal freeze
// consume only their NET ice mass: new basal ice may feed concurrent top melt.
// If freezing exhausts the available liquid pool, the assumed ice/water base
// no longer exists; this function rejects rather than continuing with a
// fictitious ocean temperature or silently omitting the remaining energy.
//
// This is a piecewise-frozen boundary approximation, not an ice-thickness ODE:
// h and the initial concentration remain fixed while that initial cover lasts.
// A caller seeking temporal convergence must refine its forcing periods.
func Period(in PeriodInput, p Parameters) (PeriodFlux, error) {
	if in.Seconds < 0 || in.Seconds > 1<<53 || in.ExposedSeaAreaM2 < 0 ||
		in.OpeningIceKg < 0 || in.AvailableIceKg < 0 || in.AvailableIceKg > in.OpeningIceKg || in.AvailableLiquidKg < 0 ||
		!finite(in.IceLatentJ) || !finite(in.OpenLatentJ) || in.IceLatentJ < 0 || in.OpenLatentJ < 0 {
		return PeriodFlux{}, fmt.Errorf("seaice: invalid period, paid latent energy, or inventory")
	}
	if in.ExposedSeaAreaM2 == 0 {
		if in.OpeningIceKg != 0 || in.AvailableIceKg != 0 || in.IceLatentJ != 0 || in.OpenLatentJ != 0 {
			return PeriodFlux{}, fmt.Errorf("seaice: ice or paid latent energy has no exposed area-time")
		}
		return PeriodFlux{}, nil
	}
	if in.Seconds == 0 {
		if in.IceLatentJ != 0 || in.OpenLatentJ != 0 {
			return PeriodFlux{}, fmt.Errorf("seaice: paid latent energy has no elapsed time")
		}
		return PeriodFlux{
			InitialIceFraction:     math.Min(1, float64(in.OpeningIceKg)/(fullCoverKgPerM2*float64(in.ExposedSeaAreaM2))),
			IceInventoryResidualKg: float64(in.AvailableIceKg),
		}, nil
	}
	if in.AvailableLiquidKg == 0 {
		return PeriodFlux{}, fmt.Errorf("seaice: exposed marine period has no available liquid ocean")
	}
	area, duration := float64(in.ExposedSeaAreaM2), float64(in.Seconds)
	fraction := math.Min(1, float64(in.OpeningIceKg)/(fullCoverKgPerM2*area))
	iceArea := fraction * area
	iceSeconds := duration
	depleted := false
	if iceArea == 0 {
		if in.IceLatentJ != 0 {
			return PeriodFlux{}, fmt.Errorf("seaice: paid ice latent energy has no ice exposure")
		}
		iceSeconds = 0
	} else {
		iceInput := in.Ice
		iceInput.IceThicknessM = float64(in.OpeningIceKg) / (periodIceDensityKgM3 * iceArea)
		full, err := iceForDuration(in, iceInput, p, iceArea, duration)
		if err != nil {
			return PeriodFlux{}, err
		}
		fullMeltJ := iceArea * duration * (full.SurfaceMeltWM2 - full.BasalFreezeWM2)
		availableJ := periodFusionJPerKg * float64(in.AvailableIceKg)
		if fullMeltJ > availableJ {
			if in.AvailableIceKg == 0 {
				// All opening ice was reserved by paid evaporation. Keep
				// its prescribed exposure for that payment; no additional
				// positive phase melt can be funded from an empty reserve.
				return PeriodFlux{}, fmt.Errorf("seaice: paid evaporation reserved all ice, but the full period still requests %.9g J of net thermal melt", fullMeltJ)
			}
			iceSeconds, err = meltTime(in, iceInput, p, iceArea, availableJ)
			if err != nil {
				return PeriodFlux{}, err
			}
			depleted = true
		}
	}
	iceExposure := iceArea * iceSeconds
	openExposure := area*duration - iceExposure
	var ice, water Flux
	var err error
	if iceExposure > 0 {
		iceInput := in.Ice
		iceInput.IceThicknessM = float64(in.OpeningIceKg) / (periodIceDensityKgM3 * iceArea)
		ice, err = iceForDuration(in, iceInput, p, iceArea, iceSeconds)
		if err != nil {
			return PeriodFlux{}, err
		}
	}
	if openExposure == 0 && in.OpenLatentJ != 0 {
		return PeriodFlux{}, fmt.Errorf("seaice: paid open-water latent energy has no open-water exposure")
	}
	if openExposure > 0 {
		waterInput := in.OpenWater
		waterInput.LatentUpWM2 = in.OpenLatentJ / openExposure
		water, err = Water(waterInput, p)
		if err != nil {
			return PeriodFlux{}, err
		}
		if !finite(water.NetAtmosphericWM2()) {
			return PeriodFlux{}, fmt.Errorf("seaice: open-water flux exceeds the supported numeric range")
		}
	}
	phaseJ := iceExposure * (ice.SurfaceMeltWM2 - ice.BasalFreezeWM2)
	if -phaseJ > periodFusionJPerKg*float64(in.AvailableLiquidKg) {
		return PeriodFlux{}, fmt.Errorf("seaice: basal freezing exhausts the liquid pool before the period ends (needs %.9g kg, has %d kg)", -phaseJ/periodFusionJPerKg, in.AvailableLiquidKg)
	}
	i, w := iceExposure/area, openExposure/area
	return PeriodFlux{
		IceSeconds: iceSeconds, InitialIceFraction: fraction,
		IceAreaSeconds: iceExposure, OpenAreaSeconds: openExposure,
		AbsorbedShortwaveJPerM2:   i*ice.AbsorbedShortwaveWM2 + w*water.AbsorbedShortwaveWM2,
		AbsorbedLongwaveJPerM2:    i*ice.AbsorbedLongwaveWM2 + w*water.AbsorbedLongwaveWM2,
		OutgoingLongwaveJPerM2:    i*ice.OutgoingLongwaveWM2 + w*water.OutgoingLongwaveWM2,
		SensibleUpJPerM2:          i*ice.SensibleUpWM2 + w*water.SensibleUpWM2,
		LatentUpJPerM2:            (in.IceLatentJ + in.OpenLatentJ) / area,
		OceanSensibleJPerM2:       w*water.NetAtmosphericWM2() - i*ice.OceanUpWM2,
		SurfaceMeltJPerM2:         i * ice.SurfaceMeltWM2,
		BasalFreezeJPerM2:         i * ice.BasalFreezeWM2,
		SurfaceBalanceErrorJPerM2: i * ice.SurfaceBalanceErrorWM2,
		IceInventoryResidualKg:    float64(in.AvailableIceKg) - phaseJ/periodFusionJPerKg,
		IceDepleted:               depleted, Ice: ice, OpenWater: water,
	}, nil
}

func iceForDuration(in PeriodInput, ice Input, p Parameters, iceArea, seconds float64) (Flux, error) {
	ice.LatentUpWM2 = in.IceLatentJ / (iceArea * seconds)
	result, err := Ice(ice, p)
	if err != nil {
		return Flux{}, fmt.Errorf("seaice: cannot pay ice latent energy during %.9g s: %w", seconds, err)
	}
	if !finite(result.NetAtmosphericWM2()) || !finite(result.ConductionUpWM2) || !finite(result.SurfaceMeltWM2) || !finite(result.BasalFreezeWM2) {
		return Flux{}, fmt.Errorf("seaice: ice flux exceeds the supported numeric range")
	}
	return result, nil
}

func meltTime(in PeriodInput, ice Input, p Parameters, iceArea, availableJ float64) (float64, error) {
	lower, upper := 0.0, float64(in.Seconds)
	if in.IceLatentJ > 0 {
		// At 0 K, emission is zero and the sensible flux goes from air
		// to ice. This is the maximum latent power compatible with a
		// positive-temperature skin under the prescribed drivers.
		withoutLatent := ice
		withoutLatent.LatentUpWM2 = 0
		zero := surfaceFlux(withoutLatent, p, 0, p.IceEmissivity)
		resistance := ice.IceThicknessM/p.IceConductivityWMK + ice.SnowThicknessM/p.SnowConductivityWMK
		maxLatent := zero.NetAtmosphericWM2() + ice.FreezingK/resistance
		if maxLatent <= 0 {
			return 0, fmt.Errorf("seaice: paid ice latent energy has no positive-temperature exposure")
		}
		lower = in.IceLatentJ / (iceArea * maxLatent)
		phaseAtLower := iceArea * lower * (ice.OceanUpWM2 - ice.FreezingK/resistance)
		if lower >= upper || phaseAtLower >= availableJ {
			return 0, fmt.Errorf("seaice: ice would melt before the already-paid latent energy can be realized at positive skin temperature")
		}
	}
	for range 80 {
		middle := (lower + upper) / 2
		if middle == lower || middle == upper {
			break
		}
		f, err := iceForDuration(in, ice, p, iceArea, middle)
		if err != nil {
			return 0, err
		}
		meltJ := iceArea * middle * (f.SurfaceMeltWM2 - f.BasalFreezeWM2)
		if meltJ < availableJ {
			lower = middle
		} else {
			upper = middle
		}
	}
	return (lower + upper) / 2, nil
}
