package v2audit

import (
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

func recordProcesses(totals map[string]*big.Int, step model.V2CellTrace, sw, lw *big.Int) {
	requested, paid, unmet := demandValues(step.Settled.Requested), demandValues(step.Settled.Paid), demandValues(step.Settled.Unmet)
	for index, name := range [4]string{"rain", "snow", "dew", "evaporation"} {
		record(totals, "water.requested_"+name+"_kg", integer(requested[index]))
		record(totals, "water.paid_"+name+"_kg", integer(paid[index]))
		record(totals, "water.unmet_"+name+"_kg", integer(unmet[index]))
	}
	f := step.Settled.Day.Flux
	values := []struct {
		name  string
		value int64
	}{
		{"water.precip_kg", f.PrecipKg}, {"water.snowfall_kg", f.SnowfallKg}, {"water.evaporation_kg", f.EvaporationKg},
		{"water.runoff_out_kg", f.RunoffKg}, {"water.runoff_in_kg", step.RunoffInKg},
		{"water.snow_melt_kg", f.MeltKg}, {"water.nonland_melt_kg", f.NonLandMeltKg}, {"water.nonland_drain_kg", f.NonLandDrainKg},
		{"water.sea_freeze_kg", f.SeaFreezeKg}, {"water.sea_melt_kg", f.SeaMeltKg},
		{"water.land_calving_kg", step.Settled.LandCalvingKg}, {"water.fixed_calving_kg", step.Settled.FixedNonLandCalvingKg}, {"water.calving_in_kg", step.CalvingInKg},
		{"water.rain_remainder_1e9th_kg", step.Settled.Day.State.PrecipRem}, {"water.snow_remainder_1e9th_kg", step.Settled.Day.State.SnowfallRem}, {"water.evap_remainder_1e9th_kg", step.Settled.Day.State.EvapRem},
		{"flora.assimilation_kg_c", step.Flora.Flux.AssimilationKgC}, {"flora.turnover_kg_c", step.Flora.Flux.TurnoverKgC}, {"flora.respiration_kg_c", step.Flora.Flux.RespirationKgC},
		{"flora.autotrophic_respiration_kg_c", step.Flora.Flux.AutotrophicRespirationKgC}, {"flora.detritus_respiration_kg_c", step.Flora.Flux.DetritusRespirationKgC},
	}
	for _, value := range values {
		record(totals, value.name, integer(value.value))
	}
	record(totals, "heat.absorbed_sw_j", sw)
	record(totals, "heat.outgoing_lw_j", lw)
}

func record(totals map[string]*big.Int, name string, value *big.Int) {
	if totals[name] == nil {
		totals[name] = new(big.Int)
	}
	totals[name].Add(totals[name], value)
}
