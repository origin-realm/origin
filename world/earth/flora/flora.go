// Package flora advances an aggregate vegetation and detritus pool on ice-free
// land. The two pools and the atmosphere boundary are accounted in kg C.
// Temperature, shortwave radiation and water are one-way forcings: this
// component does not modify evapotranspiration, heat or atmospheric CO2.
package flora

import (
	"fmt"
	"math"
	"math/bits"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	ppm = 1_000_000

	// NASA MOD17 C6.1, eq. 1.3 and Table 1: 45% of incident shortwave is
	// assumed to be PAR; 1 g C/MJ of absorbed PAR is a generic efficiency
	// within the modern biome table, not an LGM fit or PFT assignment.
	// https://www.earthdata.nasa.gov/s3fs-public/2025-04/MOD17_User_Guide_V61.pdf
	parPercent        = 45
	joulesPerKgCFixed = 1_000_000_000

	// Start-up assumptions, not a reconstructed glacial carbon inventory:
	// 0.5 kg C/m² of living vegetation, no initial active detritus. The
	// effective canopy intercepts all PAR at 1 kg live C/m² and grows
	// linearly below that density. Bare land does not spontaneously seed.
	seedAreaM2PerKgC   = 2
	fullCanopyKgCPerM2 = 1

	// The simplified daily temperature window (0–40 °C, optimum 15–25 °C)
	// and 50% soil-bucket threshold are assumptions for one aggregate PFT.
	// PALADYN likewise limits carbon fixation by temperature and soil
	// moisture, but uses different functions and distinguishes PFTs.
	// https://gmd.copernicus.org/articles/16/3501/2023/
	minGrowthMK        = 273_150
	minIdealMK         = 288_150
	maxIdealMK         = 298_150
	maxGrowthMK        = 313_150
	fullGrowthWaterPPM = 500_000

	// Single-pool rate assumptions. Live tissue turns over in roughly ten
	// years without stress; a completely dry soil bucket adds 0.1%/day.
	// Growth respiration costs 25% of gross fixation; maintenance costs
	// 0.01%/day of old live C at 20 °C. The active detritus pool (not total
	// soil C) loses 0.1%/day at the same temperature under wet conditions.
	// PALADYN similarly routes mortality to litter and conditions decay
	// on temperature and liquid soil moisture (https://doi.org/10.5194/gmd-9-3817-2016).
	backgroundTurnoverPPM = 273
	droughtTurnoverPPM    = 1_000
	constructionCostPPM   = 250_000
	maintenanceAt20CPPM   = 100
	detritusDecayAt20CPPM = 1_000

	maxIncidentShortwaveMilliWPerM2 = 1_500_000
)

// Initialize records the whole-kg seed stock for a standalone cell, not daily
// atmospheric uptake. Grid initialization uses InitializeWithSeedRemainder.
func Initialize(cell model.Cell, first model.Forcing) (model.FloraState, error) {
	state, _, err := InitializeWithSeedRemainder(cell, first, 0)
	return state, err
}

// InitializeWithSeedRemainder quantizes a fixed 0.5 kg C/m² seed stock. The
// caller passes the returned half-kg remainder (0 or 1) to its next cell in a
// deterministic order. This gives floor(total ice-free area / 2) kg C for the
// whole grid; the final half-kg is unassigned initial quantization, not a pool.
// Initialization is independent of the starting calendar month.
func InitializeWithSeedRemainder(cell model.Cell, _ model.Forcing, carryHalfKg int64) (model.FloraState, int64, error) {
	if carryHalfKg < 0 || carryHalfKg > 1 {
		return model.FloraState{}, 0, fmt.Errorf("invalid seed carry: %d half-kg C", carryHalfKg)
	}
	areaM2, err := iceFreeAreaM2(cell)
	if err != nil {
		return model.FloraState{}, 0, err
	}
	halfKg := areaM2%seedAreaM2PerKgC + carryHalfKg
	liveKgC := areaM2/seedAreaM2PerKgC + halfKg/seedAreaM2PerKgC
	return model.FloraState{LiveKgC: liveKgC}, halfKg % seedAreaM2PerKgC, nil
}

// Step reads the day's resolved ice-free land temperature, incident shortwave
// at the land surface (24-hour mean mW/m²), and post-hydrology soil liquid.
// Assimilation is gross atmospheric uptake. Autotrophic respiration charges
// growth and maintenance to live C; detritus respiration charges decomposition
// to detritus C. Turnover transfers live C to detritus C.
// All transfers are rounded down to kg C before application to either side.
func Step(cell model.Cell, temp model.Temperatures, surfaceSWMilliWPerM2 int32, water model.WaterDay, prior model.FloraState) (model.FloraDay, error) {
	areaM2, err := iceFreeAreaM2(cell)
	if err != nil {
		return model.FloraDay{}, err
	}
	if prior.LiveKgC < 0 || prior.DetritusKgC < 0 || prior.LiveKgC > math.MaxInt64-prior.DetritusKgC {
		return model.FloraDay{}, fmt.Errorf("invalid carbon stocks: live %d kg C, detritus %d kg C", prior.LiveKgC, prior.DetritusKgC)
	}
	if areaM2 == 0 {
		if prior.LiveKgC != 0 || prior.DetritusKgC != 0 {
			return model.FloraDay{}, fmt.Errorf("carbon stocks on cell without ice-free land")
		}
		return model.FloraDay{}, nil
	}
	if temp.LandMK <= 0 || surfaceSWMilliWPerM2 < 0 || surfaceSWMilliWPerM2 > maxIncidentShortwaveMilliWPerM2 {
		return model.FloraDay{}, fmt.Errorf("invalid vegetation forcing: land %d mK, shortwave %d mW/m²", temp.LandMK, surfaceSWMilliWPerM2)
	}
	if water.State.LandLiquidKg < 0 || water.LandCapacityKg < 0 {
		return model.FloraDay{}, fmt.Errorf("invalid soil bucket: liquid %d kg, capacity %d kg", water.State.LandLiquidKg, water.LandCapacityKg)
	}

	soilWaterPPM := fractionPPM(water.State.LandLiquidKg, water.LandCapacityKg)
	growthWaterPPM := fractionPPM(soilWaterPPM, fullGrowthWaterPPM)
	canopyPPM := fractionPPM(prior.LiveKgC, areaM2*fullCanopyKgCPerM2)
	activeCanopyPPM := reduced(canopyPPM, growthTemperaturePPM(temp.LandMK), ppm)
	activeCanopyPPM = reduced(activeCanopyPPM, growthWaterPPM, ppm)
	// W/m² to J/m²/day, followed by PAR partition and canopy interception.
	dayPARJPerM2 := int64(surfaceSWMilliWPerM2) * 86_400 * parPercent / (1_000 * 100)
	dayAbsorbedPARJPerM2 := reduced(dayPARJPerM2, activeCanopyPPM, ppm)
	assimilation := reduced(areaM2, dayAbsorbedPARJPerM2, joulesPerKgCFixed)

	turnoverRate := backgroundTurnoverPPM + reduced(droughtTurnoverPPM, ppm-growthWaterPPM, ppm)
	turnover := reduced(prior.LiveKgC, turnoverRate, ppm)
	temperaturePPM := respirationTemperaturePPM(temp.LandMK)
	maintenance := reduced(prior.LiveKgC, reduced(maintenanceAt20CPPM, temperaturePPM, ppm), ppm)
	decayRate := reduced(detritusDecayAt20CPPM, temperaturePPM, ppm)
	decayRate = reduced(decayRate, soilWaterPPM, ppm)
	detritusRespiration := reduced(prior.DetritusKgC, decayRate, ppm)
	growthRespiration := reduced(assimilation, constructionCostPPM, ppm)
	autotrophicRespiration := maintenance + growthRespiration

	// Apply transfers to both sides once; today's new litter does not decay
	// until a later step. The maximum maintenance plus turnover rate is <1.
	liveAfterLosses := prior.LiveKgC - turnover - maintenance
	detritus := prior.DetritusKgC - detritusRespiration + turnover
	growth := assimilation - growthRespiration
	if growth > math.MaxInt64-liveAfterLosses-detritus {
		return model.FloraDay{}, fmt.Errorf("carbon stocks exceed int64 kg C after growth")
	}
	return model.FloraDay{
		State: model.FloraState{LiveKgC: liveAfterLosses + growth, DetritusKgC: detritus},
		Flux: model.FloraFlux{
			AssimilationKgC:           assimilation,
			TurnoverKgC:               turnover,
			AutotrophicRespirationKgC: autotrophicRespiration,
			DetritusRespirationKgC:    detritusRespiration,
			RespirationKgC:            autotrophicRespiration + detritusRespiration,
		},
	}, nil
}

func iceFreeAreaM2(cell model.Cell) (int64, error) {
	if cell.AreaM2 <= 0 {
		return 0, fmt.Errorf("invalid cell area: %d m²", cell.AreaM2)
	}
	areaM2 := cell.BareLandAreaM2()
	if areaM2 < 0 || areaM2 > cell.AreaM2 {
		return 0, fmt.Errorf("ice-free land area %d m² does not partition cell area %d m²", areaM2, cell.AreaM2)
	}
	return areaM2, nil
}

func growthTemperaturePPM(temperatureMK int32) int64 {
	switch {
	case temperatureMK <= minGrowthMK || temperatureMK >= maxGrowthMK:
		return 0
	case temperatureMK < minIdealMK:
		return fractionPPM(int64(temperatureMK-minGrowthMK), minIdealMK-minGrowthMK)
	case temperatureMK > maxIdealMK:
		return fractionPPM(int64(maxGrowthMK-temperatureMK), maxGrowthMK-maxIdealMK)
	default:
		return ppm
	}
}

// Q10 = 2 is a model assumption for both respiratory rates. Use piecewise
// linear interpolation of exact 10-degree anchors, bounded at −20 and 40 °C.
func respirationTemperaturePPM(temperatureMK int32) int64 {
	offsetMK := int64(min(max(temperatureMK, 253_150), 313_150) - 253_150)
	anchorPPM := int64(62_500) << (offsetMK / 10_000)
	return anchorPPM + anchorPPM*(offsetMK%10_000)/10_000
}

func fractionPPM(amount, capacity int64) int64 {
	if capacity == 0 {
		return 0
	}
	return reduced(min(amount, capacity), ppm, capacity)
}

// reduced evaluates a nonnegative product divided by a positive denominator.
// Callers bound the quotient to int64; the intermediate product need not fit.
func reduced(amount, numerator, denominator int64) int64 {
	high, low := bits.Mul64(uint64(amount), uint64(numerator))
	quotient, _ := bits.Div64(high, low, uint64(denominator))
	return int64(quotient)
}
