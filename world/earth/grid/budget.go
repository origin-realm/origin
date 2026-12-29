package grid

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	vaporEnthalpyJPerKg  = 2_500_000
	fusionEnthalpyJPerKg = 334_000
	waterRateScale       = 1_000_000_000
)

type stockLedger struct {
	opening, closing, in, out amount
}

func (ledger *stockLedger) add(other stockLedger) {
	ledger.opening = ledger.opening.add(other.opening)
	ledger.closing = ledger.closing.add(other.closing)
	ledger.in = ledger.in.add(other.in)
	ledger.out = ledger.out.add(other.out)
}

func (ledger stockLedger) report() model.Ledger {
	return model.Ledger{
		Opening:  ledger.opening.String(),
		Closing:  ledger.closing.String(),
		In:       ledger.in.String(),
		Out:      ledger.out.String(),
		Residual: ledger.closing.sub(ledger.opening).sub(ledger.in).add(ledger.out).String(),
	}
}

var processNames = [...]string{
	"water.precip_kg", "water.snowfall_kg", "water.evaporation_kg",
	"water.land_rain_kg", "water.sea_rain_kg", "water.land_snowfall_kg", "water.sea_snowfall_kg",
	"water.land_liquid_evap_kg", "water.snow_evap_kg", "water.ocean_liquid_evap_kg", "water.sea_ice_evap_kg",
	"water.runoff_out_kg", "water.runoff_in_kg", "water.snow_melt_kg", "water.sea_freeze_kg", "water.sea_melt_kg",
	"water.vapor_import_kg", "water.vapor_export_kg", "water.snow_excess_forcing_1e9th_kg_per_s",
	"heat.absorbed_sw_j", "heat.outgoing_lw_j", "heat.vapor_import_j", "heat.vapor_export_j",
	"heat.air_latent_j", "heat.land_latent_j", "heat.ice_latent_j", "heat.sea_latent_j",
	"flora.assimilation_kg_c", "flora.turnover_kg_c", "flora.respiration_kg_c",
	"flora.autotrophic_respiration_kg_c", "flora.detritus_respiration_kg_c",
	"water.nonland_rain_kg", "water.nonland_snowfall_kg",
	"water.nonland_snow_evap_kg", "water.nonland_liquid_evap_kg",
	"water.nonland_melt_kg", "water.nonland_drain_kg", "water.requested_evaporation_kg",
}

type dailyTally struct {
	water, heat, flora stockLedger
	process            [len(processNames)]amount
}

func (total *dailyTally) add(water, heat, flora stockLedger, processes [len(processNames)]amount) {
	total.water.add(water)
	total.heat.add(heat)
	total.flora.add(flora)
	for index, quantity := range processes {
		total.process[index] = total.process[index].add(quantity)
	}
}

// Audit checks the authoritative inventories against the day's explicit
// applied process transfers. No boundary transfer is inferred from stock
// differences. The water boundary is imported/exported vapor, the heat
// boundary is radiation and that vapor's enthalpy, and the vegetation
// boundary is atmospheric fixation and respiration.
func Audit(layout model.Grid, before, after []model.CellState, today []model.CellDay, forcing []model.Forcing) (model.Budget, error) {
	var total dailyTally
	err := inspectDay(layout, before, after, today, forcing, func(_ int, water, heat, flora stockLedger, processes [len(processNames)]amount) {
		total.add(water, heat, flora, processes)
	})
	if err != nil {
		return model.Budget{}, err
	}
	process := make(map[string]string, len(processNames))
	for index, name := range processNames {
		process[name] = total.process[index].String()
	}
	return model.Budget{Water: total.water.report(), Heat: total.heat.report(), Flora: total.flora.report(), Process: process}, nil
}

func inspectDay(layout model.Grid, before, after []model.CellState, today []model.CellDay, forcing []model.Forcing,
	observe func(int, stockLedger, stockLedger, stockLedger, [len(processNames)]amount)) error {
	cells := len(layout.Cells)
	if !validShape(layout) || len(before) != cells || len(after) != cells || len(today) != cells || len(forcing) != cells {
		return fmt.Errorf("daily budget: inventories, fluxes and raw forcing must match complete grid of %d cells", cells)
	}

	runoffIn := make([]int64, cells)
	for index, cell := range layout.Cells {
		runoff := today[index].Water.Flux.RunoffKg
		if runoff == 0 {
			continue
		}
		target := cell.RunoffTo
		if runoff < 0 || target < 0 || target >= cells || layout.Cells[target].OceanAreaM2() <= 0 {
			return fmt.Errorf("daily budget: cell %d invalid runoff %d kg to cell %d", index, runoff, target)
		}
		if runoff > math.MaxInt64-runoffIn[target] {
			return fmt.Errorf("daily budget: runoff receipt overflows cell %d", target)
		}
		runoffIn[target] += runoff
	}

	for index, cell := range layout.Cells {
		if cell.AreaM2 <= 0 {
			return fmt.Errorf("daily budget: cell %d has non-positive area", index)
		}
		water := today[index].Water.Flux
		flora := today[index].Flora.Flux
		waterLedger, err := auditWater(cell.AreaM2, before[index].Water, after[index].Water, forcing[index], water, runoffIn[index])
		if err != nil {
			return fmt.Errorf("daily budget: cell %d: %w", index, err)
		}
		heatFlux, err := auditHeat(cell.AreaM2, before[index], after[index], today[index].Heat, today[index].Water)
		if err != nil {
			return fmt.Errorf("daily budget: cell %d: %w", index, err)
		}
		floraLedger, err := auditFlora(before[index].Flora, after[index].Flora, flora)
		if err != nil {
			return fmt.Errorf("daily budget: cell %d: %w", index, err)
		}

		processes := [...]amount{
			units(water.PrecipKg), units(water.SnowfallKg), units(water.EvaporationKg),
			units(water.LandRainKg), units(water.SeaRainKg), units(water.LandSnowfallKg), units(water.SeaSnowfallKg),
			units(water.LandLiquidEvapKg), units(water.SnowEvapKg), units(water.OceanLiquidEvapKg), units(water.SeaIceEvapKg),
			units(water.RunoffKg), units(runoffIn[index]), units(water.MeltKg), units(water.SeaFreezeKg), units(water.SeaMeltKg),
			units(water.ImportVaporKg), units(water.ExportVaporKg), product(int64(water.SnowExcessRate), cell.AreaM2),
			heatFlux.sw, heatFlux.lw, heatFlux.vaporIn, heatFlux.vaporOut,
			heatFlux.latent[0], heatFlux.latent[1], heatFlux.latent[2], heatFlux.latent[3],
			units(flora.AssimilationKgC), units(flora.TurnoverKgC), units(flora.RespirationKgC),
			units(flora.AutotrophicRespirationKgC), units(flora.DetritusRespirationKgC),
			units(water.NonLandRainKg), units(water.NonLandSnowfallKg),
			units(water.NonLandSnowEvapKg), units(water.NonLandLiquidEvapKg),
			units(water.NonLandMeltKg), units(water.NonLandDrainKg), units(water.RequestedEvapKg),
		}
		observe(index, waterLedger, heatFlux.ledger, floraLedger, processes)
	}
	return nil
}

func auditFlora(before, after model.FloraState, flux model.FloraFlux) (stockLedger, error) {
	if before.LiveKgC < 0 || before.DetritusKgC < 0 || after.LiveKgC < 0 || after.DetritusKgC < 0 ||
		flux.AssimilationKgC < 0 || flux.TurnoverKgC < 0 || flux.RespirationKgC < 0 ||
		flux.AutotrophicRespirationKgC < 0 || flux.DetritusRespirationKgC < 0 {
		return stockLedger{}, fmt.Errorf("vegetation inventory or transfer is negative")
	}
	ledger := stockLedger{
		opening: units(before.LiveKgC).add(units(before.DetritusKgC)),
		closing: units(after.LiveKgC).add(units(after.DetritusKgC)),
		in:      units(flux.AssimilationKgC),
		out:     units(flux.RespirationKgC),
	}
	if err := checkTransfer("vegetation + detritus", ledger.closing, ledger.opening.add(ledger.in).sub(ledger.out)); err != nil {
		return stockLedger{}, err
	}
	autoResp, detritusResp := units(flux.AutotrophicRespirationKgC), units(flux.DetritusRespirationKgC)
	if err := checkTransfer("respiration split", ledger.out, autoResp.add(detritusResp)); err != nil {
		return stockLedger{}, err
	}
	turnover := units(flux.TurnoverKgC)
	live := units(before.LiveKgC).add(ledger.in).sub(turnover).sub(autoResp)
	if err := checkTransfer("living vegetation inventory", units(after.LiveKgC), live); err != nil {
		return stockLedger{}, err
	}
	detritus := units(before.DetritusKgC).add(turnover).sub(detritusResp)
	if err := checkTransfer("detritus inventory", units(after.DetritusKgC), detritus); err != nil {
		return stockLedger{}, err
	}
	return ledger, nil
}

func checkTransfer(name string, actual, expected amount) error {
	if actual != expected {
		return fmt.Errorf("%s: got %s, expected %s (residual %s)", name, actual, expected, actual.sub(expected))
	}
	return nil
}
