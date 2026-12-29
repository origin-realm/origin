package stability

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
)

func stateDigest(states []model.CellState) string {
	digest := sha256.New()
	var encoded [19 * 8]byte
	for _, state := range states {
		words := [...]int64{state.Heat.Air.Jm2, state.Heat.Air.RemJ, state.Heat.Land.Jm2, state.Heat.Land.RemJ,
			state.Heat.Ice.Jm2, state.Heat.Ice.RemJ, state.Heat.Sea.Jm2, state.Heat.Sea.RemJ,
			state.Water.VaporKg, state.Water.SnowKg, state.Water.NonLandSnowKg, state.Water.LandLiquidKg,
			state.Water.OceanLiquidKg, state.Water.SeaIceKg, state.Water.PrecipRem, state.Water.SnowfallRem,
			state.Water.EvapRem, state.Flora.LiveKgC, state.Flora.DetritusKgC}
		for word, value := range words {
			binary.LittleEndian.PutUint64(encoded[word*8:], uint64(value))
		}
		digest.Write(encoded[:])
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func joules(energy model.Energy, area int64) *big.Int {
	return auditwhole.EnergyUnchecked(energy, area)
}

func wide(value model.WideJ) *big.Int {
	return auditwhole.Decode(value)
}

func waterStock(state model.WaterState) *big.Int {
	total := new(big.Int)
	for _, kg := range [...]int64{state.VaporKg, state.SnowKg, state.NonLandSnowKg, state.LandLiquidKg, state.OceanLiquidKg, state.SeaIceKg} {
		total.Add(total, big.NewInt(kg))
	}
	return total
}

func latent(state model.WaterState) *big.Int {
	solid := new(big.Int).Add(big.NewInt(state.SnowKg), big.NewInt(state.NonLandSnowKg))
	solid.Add(solid, big.NewInt(state.SeaIceKg)).Mul(solid, big.NewInt(model.FusionJPerKg))
	return new(big.Int).Sub(new(big.Int).Mul(big.NewInt(state.VaporKg), big.NewInt(model.VaporizationJPerKg)), solid)
}

func (o *Observer) inspectExact(day Day) (exactDaily, [11]*big.Int, []Check) {
	waterBefore, waterAfter := new(big.Int), new(big.Int)
	heatBefore, heatAfter := new(big.Int), new(big.Int)
	sw, lw := new(big.Int), new(big.Int)
	totals := [11]*big.Int{}
	for i := range totals {
		totals[i] = new(big.Int)
	}
	checks := make(map[string]Check)
	complete := true
	for _, trace := range day.Trace {
		if !o.v2 && (trace.Emitted.HasIce || trace.Settled.Ice != (model.V2IceState{})) {
			complete = false
		}
	}
	year, doy, month, _ := dateOf(day.Receipt.Day)
	check := func(name string, valid bool, cell int, detail string) {
		value := 0.0
		if !valid {
			value = 1
		}
		row, col := 0, 0
		if cell >= 0 {
			row, col = o.layout.Cells[cell].Row, o.layout.Cells[cell].Col
		}
		put(checks, Check{Name: name, Unit: "violations", Scope: "all-days", Value: value, Limit: 0, Relation: "equal", Passed: valid,
			Year: year, Day: doy, Row: row, Col: col, Detail: detail})
	}
	for index, cell := range o.layout.Cells {
		before, after, trace := day.Before[index], day.After[index], day.Trace[index]
		waterBefore.Add(waterBefore, waterStock(before.Water))
		waterAfter.Add(waterAfter, waterStock(after.Water))
		priorHeat, finalHeat := []*big.Int{joules(before.Heat.Air, cell.AreaM2), joules(before.Heat.Land, cell.AreaM2), joules(before.Heat.Sea, cell.AreaM2), joules(before.Heat.Ice, cell.AreaM2)},
			[]*big.Int{joules(after.Heat.Air, cell.AreaM2), joules(after.Heat.Land, cell.AreaM2), joules(after.Heat.Sea, cell.AreaM2), joules(after.Heat.Ice, cell.AreaM2)}
		for pool := range finalHeat {
			heatBefore.Add(heatBefore, priorHeat[pool])
			heatAfter.Add(heatAfter, finalHeat[pool])
			totals[pool].Add(totals[pool], finalHeat[pool])
		}
		heatBefore.Add(heatBefore, latent(before.Water))
		heatAfter.Add(heatAfter, latent(after.Water))
		sw.Add(sw, joules(trace.Radiated.AbsorbedSW, cell.AreaM2))
		lw.Add(lw, joules(trace.Radiated.OutgoingLW, cell.AreaM2))
		check("daily.water.no-external-source", trace.Settled.Day.Flux.ImportVaporKg == 0 && trace.Settled.Day.Flux.ExportVaporKg == 0, index, "V2 import and export must each be zero, not cancel")
		for name, kg := range map[string]int64{"vapor": after.Water.VaporKg, "land-snow": after.Water.SnowKg, "fixed-snow": after.Water.NonLandSnowKg, "soil": after.Water.LandLiquidKg, "sea-liquid": after.Water.OceanLiquidKg, "sea-ice": after.Water.SeaIceKg, "live-carbon": after.Flora.LiveKgC, "litter-carbon": after.Flora.DetritusKgC} {
			check("daily.inventory.nonnegative."+name, kg >= 0, index, fmt.Sprintf("inventory=%d", kg))
		}
		check("daily.temperature.air-range", trace.Temperature.AirMK >= 173150 && trace.Temperature.AirMK <= 338150, index, fmt.Sprintf("air_mK=%d", trace.Temperature.AirMK))
		for _, energy := range [...]model.Energy{after.Heat.Air, after.Heat.Land, after.Heat.Ice, after.Heat.Sea} {
			check("daily.energy.canonical", energy.RemJ >= 0 && energy.RemJ < cell.AreaM2, index, "whole-cell energy must have a canonical remainder")
		}
		for pool, energy := range [...]model.Energy{after.Heat.Air, after.Heat.Land, after.Heat.Sea, after.Heat.Ice} {
			check("daily.energy.applicable."+o.metrics[pool].name, o.metrics[pool].area[index] > 0 || energy == (model.Energy{}), index, "a zero-area reservoir cannot hide sensible heat behind a zero temperature")
		}
		if len(day.SeaIceCoverPPM) != 0 {
			check("daily.sea-ice.cover-domain", day.SeaIceCoverPPM[index] >= 0 && day.SeaIceCoverPPM[index] <= 1000000, index, "actual cover must be between zero and one million ppm")
		}
		for pool, value := range o.cellValues(day, index) {
			area := o.metrics[pool].area[index]
			check("daily.inventory.applicable."+o.metrics[pool].name, area != 0 || value == 0, index, "zero fixed applicability area cannot hold a modeled inventory or temperature")
			check("daily.inventory.finite."+o.metrics[pool].name, !math.IsNaN(value) && !math.IsInf(value, 0), index, "diagnostic must be finite")
		}
		if len(day.DynamicIce) != 0 {
			geometry := day.DynamicIce[index]
			area, valid := iceArea(geometry)
			open := cell.OceanAreaM2() - cell.NonLandIceM2
			valid = valid && geometry.IceMassKg >= 0 && geometry.SnowMassKg >= 0 && total(geometry.IceMassKg, geometry.SnowMassKg).Cmp(big.NewInt(after.Water.SeaIceKg)) == 0 && area.Cmp(new(big.Rat).SetInt64(open)) <= 0 && (area.Sign() != 0 || after.Water.SeaIceKg == 0)
			check("daily.sea-ice.actual-geometry", valid, index, "true ice-only mass and untruncated ice-piece area, not snow/icebergs or total open-sea area")
			if valid && area.Sign() > 0 && o.config.SeaIceDensityKgM3 > 0 && !math.IsNaN(o.config.SeaIceDensityKgM3) && !math.IsInf(o.config.SeaIceDensityKgM3, 0) {
				density := new(big.Rat).SetFloat64(o.config.SeaIceDensityKgM3)
				ratio := new(big.Rat).Quo(new(big.Rat).SetInt64(geometry.IceMassKg), new(big.Rat).Mul(area, density))
				thickness, _ := ratio.Float64()
				valid := ratio.Cmp(new(big.Rat).SetInt64(20)) <= 0
				put(checks, Check{Name: "daily.sea-ice.actual-thickness", Unit: "m", Scope: "all-days", Value: thickness, Limit: 20, Relation: "at-most", Passed: valid, Year: year, Day: doy, Row: cell.Row, Col: cell.Col})
			}
		}
		f := o.forcing(index, month)
		snowRate := min(f.PR, f.PRSN)
		rain, rainRem, rainErr := auditwhole.DailyBig(int64(f.PR-snowRate), cell.AreaM2, before.Water.PrecipRem)
		snow, snowRem, snowErr := auditwhole.DailyBig(int64(snowRate), cell.AreaM2, before.Water.SnowfallRem)
		evap, evapRem, evapErr := auditwhole.DailyBig(int64(f.Evap), cell.AreaM2, before.Water.EvapRem)
		demand := trace.Settled.Requested
		check("daily.forcing.rain", rainErr == nil && rain.IsInt64() && rain.Int64() == demand.RainKg && rainRem == after.Water.PrecipRem, index, "raw monthly rate, initial carry, request and final carry must independently agree")
		check("daily.forcing.snow", snowErr == nil && snow.IsInt64() && snow.Int64() == demand.SnowKg && snowRem == after.Water.SnowfallRem, index, "snow uses min(prsn,pr) before integration")
		check("daily.forcing.evap-dew", evapErr == nil && evap.IsInt64() && evap.Int64() != math.MinInt64 && max(evap.Int64(), 0) == demand.EvapKg && max(-evap.Int64(), 0) == demand.DewKg && evapRem == after.Water.EvapRem, index, "signed evaporation request retains its exact source carry")
		requested, paid, unmet := demandWords(demand), demandWords(trace.Settled.Paid), demandWords(trace.Settled.Unmet)
		for component, name := range []string{"rain", "snow", "dew", "evaporation"} {
			check("daily.affordability."+name, requested[component] >= 0 && paid[component] >= 0 && unmet[component] >= 0 && new(big.Int).Add(big.NewInt(paid[component]), big.NewInt(unmet[component])).Cmp(big.NewInt(requested[component])) == 0, index, "request = paid + unmet, with nonnegative components")
		}
		condensed := new(big.Int).Add(big.NewInt(paid[0]), big.NewInt(paid[1]))
		condensed.Add(condensed, big.NewInt(paid[2]))
		check("daily.affordability.available-vapor", trace.VaporAfterKg >= 0 && condensed.Cmp(big.NewInt(trace.VaporAfterKg)) <= 0, index, "precipitation and dew cannot consume unavailable post-transport vapor")
		check("daily.affordability.prepare-request", trace.Emitted.Requested == demand, index, "settlement cannot change the pre-transport raw request")
		flux := trace.Settled.Day.Flux
		check("daily.affordability.actual-paid", flux.PrecipKg-flux.SnowfallKg == paid[0] && flux.SnowfallKg == paid[1] && max(-flux.EvaporationKg, 0) == paid[2] && max(flux.EvaporationKg, 0) == paid[3], index, "actually applied rain/snow/condensation/evaporation must match paid")
		if len(day.Drivers) != 0 {
			check("daily.physics.co2-driver", day.Drivers[index].CO2MilliPPM == 190000 && day.Drivers[index].DayOfYear == doy, index, "LGM physiology must receive the pinned concentration on the actual day")
		}
	}
	for _, pool := range o.config.ExtraPools {
		pinned := day.Receipt.Budget.Process["state.extra."+pool.Name+".sha256"]
		if pinned != "" {
			check("daily.extra.native-digest."+pool.Name, pinned == inventoryDigest(day.ExtraPools[pool.Name]), -1, "the optional extra pool must match its committed per-pool digest")
		}
		for index, kg := range day.ExtraPools[pool.Name] {
			check("daily.inventory.nonnegative."+pool.Name, kg >= 0, index, "extra inventory cannot be negative")
			check("daily.inventory.applicable."+pool.Name, pool.AreaM2[index] > 0 || kg == 0, index, "extra inventory's fixed applicable area is zero")
			if pool.Kind == "water" && !pool.DiagnosticOnly {
				waterBefore.Add(waterBefore, big.NewInt(o.initialExtra[pool.Name][index]))
				waterAfter.Add(waterAfter, big.NewInt(kg))
				heatBefore.Add(heatBefore, new(big.Int).Mul(big.NewInt(o.initialExtra[pool.Name][index]), big.NewInt(pool.LatentJPerKg)))
				heatAfter.Add(heatAfter, new(big.Int).Mul(big.NewInt(kg), big.NewInt(pool.LatentJPerKg)))
			}
		}
	}
	if o.v2 {
		for i, cell := range o.layout.Cells {
			old, final := coldPools(day.BeforeIce[i]), coldPools(day.AfterIce[i])
			for pool := range old {
				heatBefore.Add(heatBefore, joules(old[pool], cell.AreaM2))
				heatAfter.Add(heatAfter, joules(final[pool], cell.AreaM2))
				totals[4+pool].Add(totals[4+pool], joules(final[pool], cell.AreaM2))
			}
		}
	}
	waterResidual := new(big.Int).Sub(waterAfter, waterBefore)
	heatResidual := new(big.Int).Sub(heatAfter, heatBefore)
	heatResidual.Sub(heatResidual, new(big.Int).Sub(sw, lw))
	if complete {
		check("daily.water.exact-global", waterResidual.Sign() == 0, -1, waterResidual.String()+" kg")
		check("daily.heat.exact-global", heatResidual.Sign() == 0, -1, heatResidual.String()+" J")
	}
	check("daily.audit.complete", day.Audit.Water.Residual == "0" && day.Audit.Heat.Residual == "0" && day.Audit.Flora.Residual == "0", -1, "the separate per-reservoir V2 audit must also be present and closed")
	check("daily.audit.native-binding", auditMatches(day.Audit, day.Receipt.Budget), -1, "audit ledgers and each actual process item must match the committed native receipt")
	for _, transfer := range o.inspectFaces(day) {
		put(checks, transfer)
	}
	if o.v2 {
		for _, c := range o.inspectCold(day) {
			put(checks, c)
		}
	}
	for _, pool := range o.inspectPools(day) {
		put(checks, pool)
	}

	totals[10].Set(heatAfter)
	return exactDaily{Complete: complete, WaterOpening: waterBefore.String(), WaterClosing: waterAfter.String(), HeatOpening: heatBefore.String(), HeatClosing: heatAfter.String(), AbsorbedSW: sw.String(), OutgoingLW: lw.String(), WaterResidual: waterResidual.String(), HeatResidual: heatResidual.String()}, totals, sortedChecks(checks)
}

func iceArea(geometry IceGeometry) (*big.Rat, bool) {
	numerator, okN := new(big.Int).SetString(geometry.AreaM2Numerator, 10)
	denominator, okD := new(big.Int).SetString(geometry.AreaM2Denominator, 10)
	if !okN || !okD || numerator.Sign() < 0 || denominator.Sign() <= 0 {
		return new(big.Rat), false
	}
	return new(big.Rat).SetFrac(numerator, denominator), true
}

func inventoryDigest(values []int64) string {
	digest := sha256.New()
	var encoded [8]byte
	for _, value := range values {
		binary.LittleEndian.PutUint64(encoded[:], uint64(value))
		digest.Write(encoded[:])
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func demandWords(demand model.WaterV2Demand) [4]int64 {
	return [4]int64{demand.RainKg, demand.SnowKg, demand.DewKg, demand.EvapKg}
}

func auditMatches(audit, committed model.Budget) bool {
	if audit.Water != committed.Water || audit.Heat != committed.Heat || audit.Flora != committed.Flora {
		return false
	}
	if len(audit.Process) == 0 || len(audit.Process) != len(committed.Process) {
		return false
	}
	for key, value := range audit.Process {
		if recorded, present := committed.Process[key]; !present || recorded != value {
			return false
		}
	}
	return true
}
