package flora

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	// Stocker et al. (2020), eqs. 10–11 and appendix B: the light-limited
	// C3 response is (Ci−Γ*)/(Ci+2Γ*), with Γ* from Bernacchi et al. (2001).
	// https://gmd.copernicus.org/articles/13/1545/2020/
	compensationPPMAt25C   = 42.75
	compensationRefKelvin  = 298.15
	compensationActivation = 37_830.0 // J/mol
	gasConstant            = 8.3145   // J/(mol K), as in Stocker et al.

	// Fixed Ci/Ca is a simplifying approximation within the observed
	// 0.6–0.8 range for C3 plants (Haxeltine and Prentice 1996, sec. II).
	// https://doi.org/10.2307/2390165
	intercellularCO2Fraction = 0.70

	// The canopy-scale quantum yield from the intermediate P-model fit
	// (Stocker et al. 2019, discussed in Stocker et al. 2020, sec. 5) is not
	// an LGM calibration. McCree's PAR energy-to-photon conversion is cited
	// in https://repository.library.noaa.gov/view/noaa/32695/noaa_32695_DS1.pdf
	canopyQuantumYield = 0.0579    // mol C/mol PAR photons before CO2 limitation
	parPhotonsPerMJ    = 4.57      // mol PAR photons/MJ PAR (McCree 1972)
	carbonKgPerMol     = 0.0120107 // kg C/mol C

	// PALADYN eqs. 76–79 and Table 5, broadleaf allometry: leaf and root
	// each hold LAI/SLA, stem holds 2.0*LAI. This is a single structural
	// proxy; it does not assign real broadleaf cover to every cell.
	// https://doi.org/10.5194/gmd-9-3817-2016
	leafAreaPerKgLeafC  = 20.0
	stemKgCPerUnitLAI   = 2.0
	canopyPARextinction = 0.5 // PALADYN Table 2 radiation-extinction scale
)

// StepV2 advances C3 vegetation using CO2 as an explicit dry-air mixing
// ratio in 0.001 ppm. The same law accepts PMIP4 LGM 190000 and CMIP6 PI
// 284317 ppm-thousandths; neither value is selected by the vegetation.
// Land temperature and available liquid water come from the resolved model
// day, not the input reference climate. Prescribed atmospheric CO2 is a
// boundary, not a prognostic stock; no water or heat is debited here.
func StepV2(cell model.Cell, temp model.Temperatures, surfaceSWMilliWPerM2 int32, water model.WaterDay, prior model.FloraState, co2MilliPPM int32) (model.FloraDay, error) {
	if co2MilliPPM <= 0 || co2MilliPPM > 1_000_000_000 {
		return model.FloraDay{}, fmt.Errorf("invalid dry-air CO2 fraction %d milli-ppm", co2MilliPPM)
	}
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
	assimilation := c3FixedKgC(areaM2, prior.LiveKgC, temp.LandMK, surfaceSWMilliWPerM2, growthWaterPPM, co2MilliPPM)

	// Retain the independently declared V1 maintenance, construction, drought
	// mortality and active-detritus priors. No rate is changed to stop drift.
	turnoverRate := backgroundTurnoverPPM + reduced(droughtTurnoverPPM, ppm-growthWaterPPM, ppm)
	turnover := reduced(prior.LiveKgC, turnoverRate, ppm)
	temperaturePPM := respirationTemperaturePPM(temp.LandMK)
	maintenance := reduced(prior.LiveKgC, reduced(maintenanceAt20CPPM, temperaturePPM, ppm), ppm)
	decayRate := reduced(detritusDecayAt20CPPM, temperaturePPM, ppm)
	decayRate = reduced(decayRate, soilWaterPPM, ppm)
	detritusRespiration := reduced(prior.DetritusKgC, decayRate, ppm)
	growthRespiration := reduced(assimilation, constructionCostPPM, ppm)
	autotrophicRespiration := maintenance + growthRespiration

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

func c3FixedKgC(areaM2, liveKgC int64, landMK, surfaceSWMilliWPerM2 int32, growthWaterPPM int64, co2MilliPPM int32) int64 {
	// The existing thermal window is an aggregate plant-activity/stress
	// prior, separate from the temperature dependence of photorespiration.
	thermalPPM := growthTemperaturePPM(landMK)
	if liveKgC == 0 || thermalPPM == 0 || growthWaterPPM == 0 || surfaceSWMilliWPerM2 == 0 {
		return 0
	}
	liveDensity := float64(liveKgC) / float64(areaM2)
	leafAreaIndex := liveDensity / (2/leafAreaPerKgLeafC + stemKgCPerUnitLAI)
	// Expm1 preserves a sparse canopy even below one part per million.
	canopyShare := -math.Expm1(-canopyPARextinction * leafAreaIndex)
	activity := float64(thermalPPM) / ppm * (float64(growthWaterPPM) / ppm)
	parMJPerM2 := float64(surfaceSWMilliWPerM2) * float64(model.SecondsPerDay) * (parPercent / 100.0) / 1e9
	lightYield := canopyQuantumYield * parPhotonsPerMJ * carbonKgPerMol
	co2Efficiency := lightLimitedC3Efficiency(landMK, co2MilliPPM)
	// One mass rounding, after multiplying by the exact area. Maximum
	// incident PAR and the bounded quantum yield imply less than 0.186
	// kg C/m² per day; the whole-cell result fits in int64. Sub-kg daily
	// transfers are below the declared stock/flux resolution, not forced up.
	return int64(parMJPerM2 * canopyShare * activity * lightYield * co2Efficiency * float64(areaM2))
}

// This is only the electron-transport-limited term, not a full leaf optimum
// or a bound that guarantees actual carboxylation rates. It omits Rubisco
// capacity, C4, acclimation and stomatal/VPD feedback. At fixed oxygen mole
// fraction and Ci/Ca, pressure cancels from this ratio; we do not infer that
// altitude has no effect on actual plants.
func lightLimitedC3Efficiency(landMK, co2MilliPPM int32) float64 {
	landKelvin := float64(landMK) / 1_000
	compensationPPM := compensationPPMAt25C * math.Exp(compensationActivation/gasConstant*(1/compensationRefKelvin-1/landKelvin))
	ciPPM := intercellularCO2Fraction * float64(co2MilliPPM) / 1_000
	return max(0, (ciPPM-compensationPPM)/(ciPPM+2*compensationPPM))
}
