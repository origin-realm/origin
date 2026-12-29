// Package v2audit independently checks the V2 process trace using whole-cell
// integer inventories. It does not call the transport solver or water model.
package v2audit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

const rateScale int64 = 1_000_000_000

type faceTotals struct {
	vapor, air, liquid, sea []*big.Int
}

type ledger struct {
	opening, closing, in, out big.Int
}

// Audit checks an entire settled day, including the exact endpoints of each
// horizontal transfer. The only heat boundary admitted is radiation; there
// is no external water boundary in this law.
func Audit(layout model.Grid, before, after []model.V2CellState, forcing []model.Forcing, trace []model.V2CellTrace, airFaces []model.FaceTransfer, seaFaces []model.SeaFaceTransfer) (model.Budget, error) {
	count := len(layout.Cells)
	if layout.Rows <= 0 || layout.Cols <= 0 || layout.Rows > count || layout.Cols != count/layout.Rows || layout.Rows*layout.Cols != count ||
		len(before) != count || len(after) != count || len(forcing) != count || len(trace) != count {
		return model.Budget{}, fmt.Errorf("V2 audit: incomplete or invalid grid-shaped day")
	}
	dayOfYear := trace[0].WaterParams.DayOfYear
	if dayOfYear < 1 || dayOfYear > 365 {
		return model.Budget{}, fmt.Errorf("V2 audit: invalid global calendar day")
	}
	for index, step := range trace {
		if step.WaterParams.DayOfYear != dayOfYear {
			return model.Budget{}, fmt.Errorf("V2 audit: cell %d did not use the one global calendar day", index)
		}
	}
	transport, err := checkFaces(layout, airFaces, seaFaces)
	if err != nil {
		return model.Budget{}, err
	}
	runoff := zeroes(count)
	calving := zeroes(count)
	calvingHeat := zeroes(count)
	for index, cell := range layout.Cells {
		if err := checkCellGeometry(cell); err != nil {
			return model.Budget{}, fmt.Errorf("V2 audit: cell %d: %w", index, err)
		}
		step := trace[index]
		flow := step.Settled.Day.Flux.RunoffKg
		if flow < 0 || (flow != 0 && !wetTarget(layout, cell.RunoffTo)) {
			return model.Budget{}, fmt.Errorf("V2 audit: invalid runoff %d at cell %d", flow, index)
		}
		if flow != 0 {
			runoff[cell.RunoffTo].Add(runoff[cell.RunoffTo], integer(flow))
		}
		for _, parcel := range []struct {
			mass   int64
			cold   model.WideJ
			target int
		}{
			{step.Settled.LandCalvingKg, step.Settled.LandCalvingHeatJ, step.LandCalvingTo},
			{step.Settled.FixedNonLandCalvingKg, step.Settled.FixedNonLandCalvingHeatJ, step.ShelfCalvingTo},
		} {
			if parcel.mass < 0 || (parcel.mass != 0 && (!wetTarget(layout, parcel.target) || openArea(layout.Cells[parcel.target]) == 0)) {
				return model.Budget{}, fmt.Errorf("V2 audit: invalid solid-water destination at cell %d", index)
			}
			cold := wide(parcel.cold)
			if parcel.mass == 0 && cold.Sign() != 0 {
				return model.Budget{}, fmt.Errorf("V2 audit: heat moves without calved mass at cell %d", index)
			}
			if parcel.mass != 0 {
				calving[parcel.target].Add(calving[parcel.target], integer(parcel.mass))
				calvingHeat[parcel.target].Add(calvingHeat[parcel.target], cold)
			}
		}
	}

	var water, heat, flora ledger
	process := make(map[string]*big.Int)
	for index, cell := range layout.Cells {
		step := trace[index]
		if err := equal("runoff received", integer(step.RunoffInKg), runoff[index]); err != nil {
			return model.Budget{}, at(index, err)
		}
		if err := equal("calving received", integer(step.CalvingInKg), calving[index]); err != nil {
			return model.Budget{}, at(index, err)
		}
		if err := equal("calving sensible heat received", wide(step.CalvingInHeatJ), calvingHeat[index]); err != nil {
			return model.Budget{}, at(index, err)
		}
		if err := checkRequests(cell.AreaM2, before[index].Physical.Water, after[index].Physical.Water, forcing[index], step); err != nil {
			return model.Budget{}, at(index, err)
		}
		if err := checkWater(cell, before[index].Physical.Water, after[index].Physical.Water, step, transport.vapor[index], transport.liquid[index]); err != nil {
			return model.Budget{}, at(index, err)
		}
		sw, lw, err := checkHeat(cell, before[index].Physical, after[index].Physical, step, transport.air[index], transport.sea[index])
		if err != nil {
			return model.Budget{}, at(index, err)
		}
		if err := checkFlora(before[index].Physical.Flora, after[index].Physical.Flora, step.Flora); err != nil {
			return model.Budget{}, at(index, err)
		}
		if cell.BareLandAreaM2() == 0 && (before[index].Physical.Flora != (model.FloraState{}) || after[index].Physical.Flora != (model.FloraState{}) || step.Flora.Flux != (model.FloraFlux{})) {
			return model.Budget{}, at(index, fmt.Errorf("vegetation occupies a surface with no bare land"))
		}
		if err := checkIce(cell, before[index], after[index], step); err != nil {
			return model.Budget{}, at(index, err)
		}
		water.opening.Add(&water.opening, add(waterStock(before[index].Physical.Water), iceMass(before[index].Ice)))
		water.closing.Add(&water.closing, add(waterStock(after[index].Physical.Water), iceMass(after[index].Ice)))
		heat.opening.Add(&heat.opening, add(enthalpy(before[index].Physical, cell.AreaM2), iceEnthalpy(before[index].Ice, cell.AreaM2)))
		heat.closing.Add(&heat.closing, add(enthalpy(after[index].Physical, cell.AreaM2), iceEnthalpy(after[index].Ice, cell.AreaM2)))
		heat.in.Add(&heat.in, sw)
		heat.out.Add(&heat.out, lw)
		flora.opening.Add(&flora.opening, carbon(before[index].Physical.Flora))
		flora.closing.Add(&flora.closing, carbon(after[index].Physical.Flora))
		flora.in.Add(&flora.in, integer(step.Flora.Flux.AssimilationKgC))
		flora.out.Add(&flora.out, integer(step.Flora.Flux.RespirationKgC))
		recordProcesses(process, step, sw, lw)
	}
	result := model.Budget{Water: water.report(), Heat: heat.report(), Flora: flora.report(), Process: make(map[string]string, len(process))}
	if result.Water.Residual != "0" || result.Heat.Residual != "0" || result.Flora.Residual != "0" {
		return model.Budget{}, fmt.Errorf("V2 audit: global water/enthalpy/carbon did not close: %s/%s/%s", result.Water.Residual, result.Heat.Residual, result.Flora.Residual)
	}
	for key, value := range process {
		result.Process[key] = value.String()
	}
	var vaporMoved, airMoved, liquidMoved, seaMoved big.Int
	for _, face := range airFaces {
		vaporMoved.Add(&vaporMoved, new(big.Int).Abs(integer(face.VaporKg)))
		airMoved.Add(&airMoved, new(big.Int).Abs(wide(face.DryAirJ)))
	}
	for _, face := range seaFaces {
		liquidMoved.Add(&liquidMoved, new(big.Int).Abs(integer(face.LiquidKg)))
		seaMoved.Add(&seaMoved, new(big.Int).Abs(wide(face.J)))
	}
	result.Process["transport.air_vapor_moved_kg"] = vaporMoved.String()
	result.Process["transport.air_sensible_moved_j"] = airMoved.String()
	result.Process["transport.sea_liquid_moved_kg"] = liquidMoved.String()
	result.Process["transport.sea_sensible_moved_j"] = seaMoved.String()
	result.Process["calendar.day_of_year"] = fmt.Sprint(dayOfYear)
	return result, nil
}

func checkFaces(layout model.Grid, air []model.FaceTransfer, sea []model.SeaFaceTransfer) (faceTotals, error) {
	n := len(layout.Cells)
	result := faceTotals{zeroes(n), zeroes(n), zeroes(n), zeroes(n)}
	seen := make(map[[2]int]bool, len(air))
	for _, face := range air {
		if err := checkFace(layout, face.From, face.To, seen); err != nil {
			return faceTotals{}, fmt.Errorf("V2 audit: air %w", err)
		}
		transfer(result.vapor, face.From, face.To, integer(face.VaporKg))
		transfer(result.air, face.From, face.To, wide(face.DryAirJ))
	}
	clear(seen)
	for _, face := range sea {
		if err := checkFace(layout, face.From, face.To, seen); err != nil {
			return faceTotals{}, fmt.Errorf("V2 audit: sea %w", err)
		}
		if !wetTarget(layout, face.From) || !wetTarget(layout, face.To) {
			return faceTotals{}, fmt.Errorf("V2 audit: sea face touches a dry cell")
		}
		transfer(result.liquid, face.From, face.To, integer(face.LiquidKg))
		transfer(result.sea, face.From, face.To, wide(face.J))
	}
	return result, nil
}

func checkFace(layout model.Grid, from, to int, seen map[[2]int]bool) error {
	if from < 0 || from >= to || to >= len(layout.Cells) {
		return fmt.Errorf("face endpoints must be canonical From < To")
	}
	fr, fc := from/layout.Cols, from%layout.Cols
	tr, tc := to/layout.Cols, to%layout.Cols
	adjacent := (fc == tc && tr-fr == 1) || (fr == tr && (tc-fc == 1 || tc-fc == layout.Cols-1))
	if !adjacent {
		return fmt.Errorf("non-neighbor face %d -> %d (no cross-pole face is allowed)", from, to)
	}
	key := [2]int{from, to}
	if seen[key] {
		return fmt.Errorf("face %d -> %d was settled more than once", from, to)
	}
	seen[key] = true
	return nil
}

func checkRequests(area int64, before, after model.WaterState, forcing model.Forcing, step model.V2CellTrace) error {
	if forcing.PR < 0 || forcing.PRSN < 0 {
		return fmt.Errorf("negative precipitation forcing")
	}
	solid := min(forcing.PR, forcing.PRSN)
	rain, rainRem, err := integrate(forcing.PR-solid, area, before.PrecipRem)
	if err != nil {
		return err
	}
	snow, snowRem, err := integrate(solid, area, before.SnowfallRem)
	if err != nil {
		return err
	}
	evap, evapRem, err := integrate(forcing.Evap, area, before.EvapRem)
	if err != nil {
		return err
	}
	if evap == -1<<63 {
		return fmt.Errorf("signed vapor request cannot be represented as a nonnegative magnitude")
	}
	want := model.WaterV2Demand{RainKg: rain, SnowKg: snow, EvapKg: max(0, evap), DewKg: max(0, -evap)}
	if step.Emitted.Requested != want || step.Settled.Requested != want {
		return fmt.Errorf("rain/snow/dew/evap requests do not match original forcing and opening remainders")
	}
	if after.PrecipRem != rainRem || after.SnowfallRem != snowRem || after.EvapRem != evapRem ||
		step.Emitted.Day.State.PrecipRem != rainRem || step.Emitted.Day.State.SnowfallRem != snowRem || step.Emitted.Day.State.EvapRem != evapRem {
		return fmt.Errorf("rain/snow/evap forcing remainder does not match exact integration")
	}
	if step.Settled.Day.Flux.RequestedEvapKg != evap || step.Emitted.Day.Flux.RequestedEvapKg != evap ||
		step.Settled.Day.Flux.SnowExcessRate != forcing.PRSN-solid || step.Emitted.Day.Flux.SnowExcessRate != forcing.PRSN-solid {
		return fmt.Errorf("raw vapor request or snow excess was changed")
	}
	requested, paid, unmet := demandValues(want), demandValues(step.Settled.Paid), demandValues(step.Settled.Unmet)
	for index, name := range [4]string{"rain", "snow", "dew", "evaporation"} {
		if paid[index] < 0 || unmet[index] < 0 || paid[index] > requested[index] || unmet[index] != requested[index]-paid[index] {
			return fmt.Errorf("%s request does not equal paid plus unmet", name)
		}
	}
	if step.Emitted.Paid.RainKg != 0 || step.Emitted.Paid.SnowKg != 0 || step.Emitted.Paid.DewKg != 0 ||
		step.Emitted.Paid.EvapKg != step.Settled.Paid.EvapKg {
		return fmt.Errorf("evaporation preparation paid precipitation or changed after transport")
	}
	flux := step.Settled.Day.Flux
	if err := equal("paid precipitation", integer(flux.PrecipKg), add(integer(paid[0]), integer(paid[1]))); err != nil {
		return err
	}
	if flux.SnowfallKg != paid[1] || flux.EvaporationKg != paid[3]-paid[2] {
		return fmt.Errorf("applied rain/snow/dew/evaporation differs from paid demand")
	}
	condensed := add(integer(paid[0]), integer(paid[1]), integer(paid[2]))
	if condensed.Cmp(integer(step.VaporAfterKg)) > 0 {
		return fmt.Errorf("condensation spent more than the available post-transport vapor")
	}
	if step.VaporAfterKg < 0 {
		return fmt.Errorf("negative post-transport vapor")
	}
	total := add(integer(want.RainKg), integer(want.SnowKg), integer(want.DewKg))
	available := new(big.Int).Set(total)
	if available.Cmp(integer(step.VaporAfterKg)) > 0 {
		available.SetInt64(step.VaporAfterKg)
	}
	rainPaid, rainAndSnowPaid := new(big.Int), new(big.Int)
	if total.Sign() > 0 {
		rainPaid.Quo(new(big.Int).Mul(available, integer(want.RainKg)), total)
		rainAndSnowPaid.Quo(new(big.Int).Mul(available, add(integer(want.RainKg), integer(want.SnowKg))), total)
	}
	for _, check := range []equation{
		{"proportional paid rain", integer(paid[0]), rainPaid},
		{"proportional paid snow", integer(paid[1]), sub(rainAndSnowPaid, rainPaid)},
		{"proportional paid dew", integer(paid[2]), sub(available, rainAndSnowPaid)},
	} {
		if err := equal(check.name, check.got, check.want); err != nil {
			return err
		}
	}
	return nil
}

func checkWater(cell model.Cell, before, after model.WaterState, step model.V2CellTrace, vaporNet, liquidNet *big.Int) error {
	prepared, settled := step.Emitted.Day, step.Settled.Day
	if err := validWater(cell, before); err != nil {
		return err
	}
	for _, state := range []model.WaterState{prepared.State, settled.State, after} {
		if err := validWater(cell, state); err != nil {
			return err
		}
	}
	if prepared.Flux.ImportVaporKg != 0 || prepared.Flux.ExportVaporKg != 0 || settled.Flux.ImportVaporKg != 0 || settled.Flux.ExportVaporKg != 0 {
		return fmt.Errorf("V2 water has an external vapor import or export")
	}
	p, f := prepared.Flux, settled.Flux
	if err := validFlux(p); err != nil {
		return err
	}
	if err := validFlux(f); err != nil {
		return err
	}
	if p.PrecipKg != 0 || p.SnowfallKg != 0 || p.MeltKg != 0 || p.NonLandMeltKg != 0 || p.RunoffKg != 0 || p.NonLandDrainKg != 0 || p.EvaporationKg < 0 {
		return fmt.Errorf("pre-transport evaporation spent a later process")
	}
	if p.EvaporationKg != step.Emitted.Paid.EvapKg {
		return fmt.Errorf("prepared evaporation differs from paid request")
	}
	if err := checkSurfaceSplit(f); err != nil {
		return err
	}
	if err := checkSurfaceSplit(p); err != nil {
		return err
	}
	if err := checkMarineEvap(cell, before, step); err != nil {
		return err
	}
	if err := checkMarine(cell, before, step); err != nil {
		return err
	}
	checks := []equation{
		{"prepared vapor", integer(prepared.State.VaporKg), add(integer(before.VaporKg), integer(p.EvaporationKg))},
		{"prepared land snow", integer(prepared.State.SnowKg), sub(integer(before.SnowKg), integer(p.SnowEvapKg))},
		{"prepared land liquid", integer(prepared.State.LandLiquidKg), sub(integer(before.LandLiquidKg), integer(p.LandLiquidEvapKg))},
		{"prepared fixed-cover snow", integer(prepared.State.NonLandSnowKg), sub(integer(before.NonLandSnowKg), integer(p.NonLandSnowEvapKg))},
		{"prepared sea liquid", integer(prepared.State.OceanLiquidKg), add(integer(before.OceanLiquidKg), neg(integer(p.OceanLiquidEvapKg)), neg(integer(p.SeaFreezeKg)), integer(p.SeaMeltKg))},
		{"prepared sea ice", integer(prepared.State.SeaIceKg), add(integer(before.SeaIceKg), neg(integer(p.SeaIceEvapKg)), integer(p.SeaFreezeKg), neg(integer(p.SeaMeltKg)))},
		{"post-face vapor", integer(step.VaporAfterKg), add(integer(prepared.State.VaporKg), vaporNet)},
		{"post-face sea liquid", integer(step.SeaLiquidAfterKg), add(integer(prepared.State.OceanLiquidKg), liquidNet)},
		{"final vapor", integer(after.VaporKg), add(integer(before.VaporKg), vaporNet, integer(f.EvaporationKg), neg(integer(f.PrecipKg)))},
		{"final land snow", integer(after.SnowKg), add(integer(before.SnowKg), integer(f.LandSnowfallKg), neg(integer(f.MeltKg)), neg(integer(f.SnowEvapKg)), neg(integer(step.Settled.IceFlux.LandSMBIn.MassKg)))},
		{"final land liquid", integer(after.LandLiquidKg), add(integer(before.LandLiquidKg), integer(f.LandRainKg), integer(f.MeltKg), neg(integer(f.LandLiquidEvapKg)), neg(integer(f.RunoffKg)))},
		{"final fixed-cover snow", integer(after.NonLandSnowKg), add(integer(before.NonLandSnowKg), integer(f.NonLandSnowfallKg), neg(integer(f.NonLandMeltKg)), neg(integer(f.NonLandSnowEvapKg)), neg(integer(step.Settled.IceFlux.ShelfSMBIn.MassKg)))},
		{"fixed-cover drainage", integer(f.NonLandDrainKg), add(integer(f.NonLandRainKg), integer(f.NonLandMeltKg), neg(integer(f.NonLandLiquidEvapKg)))},
		{"final sea liquid", integer(after.OceanLiquidKg), add(integer(before.OceanLiquidKg), liquidNet, integer(f.SeaRainKg), neg(integer(f.OceanLiquidEvapKg)), neg(integer(f.SeaFreezeKg)), integer(f.SeaMeltKg), integer(step.RunoffInKg), integer(f.NonLandDrainKg), integer(step.Settled.IceFlux.IcebergMelt.MassKg))},
		{"final sea ice", integer(after.SeaIceKg), add(integer(before.SeaIceKg), integer(f.SeaSnowfallKg), neg(integer(f.SeaIceEvapKg)), integer(f.SeaFreezeKg), neg(integer(f.SeaMeltKg)))},
	}
	for _, check := range checks {
		if err := equal(check.name, check.got, check.want); err != nil {
			return err
		}
	}
	local := after
	local.OceanLiquidKg -= step.RunoffInKg
	if local != settled.State {
		return fmt.Errorf("settled water state is not the exact pre-receipt local state")
	}
	if step.VaporAfterKg < 0 || step.SeaLiquidAfterKg < 0 || step.RunoffInKg < 0 || step.CalvingInKg < 0 {
		return fmt.Errorf("negative post-transport stock or receipt")
	}
	return nil
}

func checkMarine(cell model.Cell, before model.WaterState, step model.V2CellTrace) error {
	p := step.Emitted
	m := p.MarinePhase
	for _, mass := range []int64{m.OpenFreezeKg, m.OpenMeltKg, m.BasalFreezeKg, m.BasalMeltKg, m.SurfaceMeltKg} {
		if mass < 0 {
			return fmt.Errorf("negative marine phase subtransfer")
		}
	}
	if !p.MarineHandled {
		if openArea(cell) > 0 || m != (model.V2MarinePhase{}) || p.Day.Flux.SeaFreezeKg != 0 || p.Day.Flux.SeaMeltKg != 0 {
			return fmt.Errorf("marine phase was not handled before transport")
		}
		return nil
	}
	if err := equal("marine freeze subtransfers", integer(p.Day.Flux.SeaFreezeKg), add(integer(m.OpenFreezeKg), integer(m.BasalFreezeKg))); err != nil {
		return err
	}
	if err := equal("marine melt subtransfers", integer(p.Day.Flux.SeaMeltKg), add(integer(m.OpenMeltKg), integer(m.BasalMeltKg), integer(m.SurfaceMeltKg))); err != nil {
		return err
	}
	if step.Settled.Day.Flux.SeaFreezeKg != p.Day.Flux.SeaFreezeKg || step.Settled.Day.Flux.SeaMeltKg != p.Day.Flux.SeaMeltKg {
		return fmt.Errorf("marine phase was applied again after transport")
	}
	if integer(p.Day.Flux.SeaFreezeKg).Cmp(sub(integer(before.OceanLiquidKg), integer(p.Day.Flux.OceanLiquidEvapKg))) > 0 ||
		integer(p.Day.Flux.SeaMeltKg).Cmp(sub(integer(before.SeaIceKg), integer(p.Day.Flux.SeaIceEvapKg))) > 0 {
		return fmt.Errorf("marine phase spent new precipitation or a phase product instead of opening post-evaporation water")
	}
	return nil
}

type equation struct {
	name      string
	got, want *big.Int
}

func checkSurfaceSplit(f model.WaterFlux) error {
	checks := []equation{
		{"rain surface split", sub(integer(f.PrecipKg), integer(f.SnowfallKg)), add(integer(f.LandRainKg), integer(f.NonLandRainKg), integer(f.SeaRainKg))},
		{"snow surface split", integer(f.SnowfallKg), add(integer(f.LandSnowfallKg), integer(f.NonLandSnowfallKg), integer(f.SeaSnowfallKg))},
		{"vapor surface split", integer(f.EvaporationKg), add(integer(f.LandLiquidEvapKg), integer(f.SnowEvapKg), integer(f.NonLandLiquidEvapKg), integer(f.NonLandSnowEvapKg), integer(f.OceanLiquidEvapKg), integer(f.SeaIceEvapKg))},
	}
	for _, check := range checks {
		if err := equal(check.name, check.got, check.want); err != nil {
			return err
		}
	}
	for _, amount := range []int64{f.LandLiquidEvapKg, f.SnowEvapKg, f.NonLandLiquidEvapKg, f.NonLandSnowEvapKg, f.OceanLiquidEvapKg, f.SeaIceEvapKg} {
		if (f.EvaporationKg >= 0 && amount < 0) || (f.EvaporationKg <= 0 && amount > 0) {
			return fmt.Errorf("surface vapor exchange reverses the day's common direction")
		}
	}
	return nil
}
