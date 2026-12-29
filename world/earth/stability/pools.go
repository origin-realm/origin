package stability

import (
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

func total(terms ...int64) *big.Int {
	value := new(big.Int)
	for _, term := range terms {
		value.Add(value, big.NewInt(term))
	}
	return value
}

func deduct(value *big.Int, terms ...int64) *big.Int {
	for _, term := range terms {
		value.Sub(value, big.NewInt(term))
	}
	return value
}

// inspectPools independently reconstructs the affected reservoirs from the
// explicitly applied transfers. It never derives a flux from a stock delta.
func (o *Observer) inspectPools(day Day) []Check {
	n := len(o.layout.Cells)
	runoff, calving, calvingHeat, vapor, seaLiquid := make([]*big.Int, n), make([]*big.Int, n), make([]*big.Int, n), make([]*big.Int, n), make([]*big.Int, n)
	for cell := 0; cell < n; cell++ {
		runoff[cell], calving[cell], calvingHeat[cell], vapor[cell], seaLiquid[cell] = new(big.Int), new(big.Int), new(big.Int), new(big.Int), new(big.Int)
	}
	validRoutes := true
	for cell, geometry := range o.layout.Cells {
		trace := day.Trace[cell]
		flow := trace.Settled.Day.Flux.RunoffKg
		if flow < 0 {
			validRoutes = false
		}
		if flow > 0 {
			target := geometry.RunoffTo
			if target < 0 || target >= n || o.layout.Cells[target].OceanAreaM2() <= 0 {
				validRoutes = false
			} else {
				runoff[target].Add(runoff[target], big.NewInt(flow))
			}
		}
		land, fixed := trace.Settled.LandCalvingKg, trace.Settled.FixedNonLandCalvingKg
		if land < 0 || fixed < 0 {
			validRoutes = false
		}
		for _, leg := range []struct {
			target int
			mass   int64
			heat   model.WideJ
		}{
			{trace.LandCalvingTo, land, trace.Settled.LandCalvingHeatJ}, {trace.ShelfCalvingTo, fixed, trace.Settled.FixedNonLandCalvingHeatJ},
		} {
			if leg.mass == 0 && leg.heat == (model.WideJ{}) {
				continue
			}
			target := leg.target
			if target < 0 || target >= n || o.layout.Cells[target].OceanAreaM2()-o.layout.Cells[target].NonLandIceM2 <= 0 {
				validRoutes = false
			} else {
				calving[target].Add(calving[target], big.NewInt(leg.mass))
				calvingHeat[target].Add(calvingHeat[target], wide(leg.heat))
			}
		}

	}
	for _, face := range day.AirFaces {
		if face.From < 0 || face.To >= n || face.From >= face.To {
			continue
		}
		vapor[face.From].Sub(vapor[face.From], big.NewInt(face.VaporKg))
		vapor[face.To].Add(vapor[face.To], big.NewInt(face.VaporKg))
	}
	for _, face := range day.SeaFaces {
		if face.From < 0 || face.To >= n || face.From >= face.To {
			continue
		}
		seaLiquid[face.From].Sub(seaLiquid[face.From], big.NewInt(face.LiquidKg))
		seaLiquid[face.To].Add(seaLiquid[face.To], big.NewInt(face.LiquidKg))
	}
	checks := make(map[string]Check)
	year, doy, _, _ := dateOf(day.Receipt.Day)
	check := func(name string, valid bool, cell int, detail string) {
		value := 0.0
		if !valid {
			value = 1
		}
		c := Check{Name: "daily.pools." + name, Unit: "violations", Scope: "all-days", Value: value, Relation: "equal", Passed: valid, Year: year, Day: doy, Detail: detail}
		if cell >= 0 {
			c.Row, c.Col = o.layout.Cells[cell].Row, o.layout.Cells[cell].Col
		}
		put(checks, c)
	}
	check("routing", validRoutes, -1, "liquid runoff and solid calving must name a valid receiving surface")
	for cell, geometry := range o.layout.Cells {
		before, after, trace := day.Before[cell], day.After[cell], day.Trace[cell]
		f := trace.Settled.Day.Flux
		expectedVapor := deduct(total(before.Water.VaporKg, f.EvaporationKg), f.PrecipKg)
		expectedVapor.Add(expectedVapor, vapor[cell])
		expected := map[string]*big.Int{
			"vapor":       expectedVapor,
			"land-snow":   deduct(total(before.Water.SnowKg, f.LandSnowfallKg), f.SnowEvapKg, f.MeltKg, trace.Settled.IceFlux.LandSMBIn.MassKg),
			"fixed-snow":  deduct(total(before.Water.NonLandSnowKg, f.NonLandSnowfallKg), f.NonLandSnowEvapKg, f.NonLandMeltKg, trace.Settled.IceFlux.ShelfSMBIn.MassKg),
			"soil-liquid": deduct(total(before.Water.LandLiquidKg, f.LandRainKg, f.MeltKg), f.LandLiquidEvapKg, f.RunoffKg),
			"sea-ice":     deduct(total(before.Water.SeaIceKg, f.SeaSnowfallKg, f.SeaFreezeKg), f.SeaIceEvapKg, f.SeaMeltKg),
			"sea-liquid":  deduct(total(before.Water.OceanLiquidKg, f.SeaRainKg, f.NonLandDrainKg, f.SeaMeltKg, trace.Settled.IceFlux.IcebergMelt.MassKg), f.OceanLiquidEvapKg, f.SeaFreezeKg),
		}
		expected["sea-liquid"].Add(expected["sea-liquid"], runoff[cell]).Add(expected["sea-liquid"], seaLiquid[cell])
		actual := map[string]int64{"vapor": after.Water.VaporKg, "land-snow": after.Water.SnowKg, "fixed-snow": after.Water.NonLandSnowKg, "soil-liquid": after.Water.LandLiquidKg, "sea-ice": after.Water.SeaIceKg, "sea-liquid": after.Water.OceanLiquidKg}
		for name, value := range expected {
			check(name, value.Cmp(big.NewInt(actual[name])) == 0, cell, "applied fluxes must reproduce the individual reservoir, not only the global total")
		}
		check("runoff-in", runoff[cell].Cmp(big.NewInt(trace.RunoffInKg)) == 0, cell, "receiver must match all named liquid discharges")
		check("calving-in", calving[cell].Cmp(big.NewInt(trace.CalvingInKg)) == 0 && calvingHeat[cell].Cmp(wide(trace.CalvingInHeatJ)) == 0, cell, "receiver must match solid mass and carried sensible heat; phase enthalpy follows the same mass")
		flora := trace.Flora.Flux
		live := deduct(total(before.Flora.LiveKgC, flora.AssimilationKgC), flora.TurnoverKgC, flora.AutotrophicRespirationKgC)
		litter := deduct(total(before.Flora.DetritusKgC, flora.TurnoverKgC), flora.DetritusRespirationKgC)
		check("live-carbon", live.Cmp(big.NewInt(after.Flora.LiveKgC)) == 0, cell, "live carbon includes actual assimilation, turnover and autotrophic respiration")
		check("litter-carbon", litter.Cmp(big.NewInt(after.Flora.DetritusKgC)) == 0, cell, "litter carbon includes turnover and decomposition")
		check("respiration-components", total(flora.AutotrophicRespirationKgC, flora.DetritusRespirationKgC).Cmp(big.NewInt(flora.RespirationKgC)) == 0, cell, "reported total respiration equals its actual two components")
		heat := []*big.Int{
			new(big.Int).Add(new(big.Int).Sub(joules(trace.AirAfter, geometry.AreaM2), joules(trace.Emitted.Day.Latent.Air, geometry.AreaM2)), joules(trace.Settled.Day.Latent.Air, geometry.AreaM2)),
			new(big.Int).Add(joules(trace.Radiated.State.Land, geometry.AreaM2), joules(trace.Settled.Day.Latent.Land, geometry.AreaM2)),
			new(big.Int).Add(joules(trace.Radiated.State.Ice, geometry.AreaM2), joules(trace.Settled.Day.Latent.Ice, geometry.AreaM2)),
			new(big.Int).Add(new(big.Int).Sub(joules(trace.SeaAfter, geometry.AreaM2), joules(trace.Emitted.Day.Latent.Sea, geometry.AreaM2)), joules(trace.Settled.Day.Latent.Sea, geometry.AreaM2)),
		}
		for pool, energy := range [...]model.Energy{after.Heat.Air, after.Heat.Land, after.Heat.Ice, after.Heat.Sea} {
			check([]string{"air-heat", "land-heat", "ice-heat", "sea-heat"}[pool], heat[pool].Cmp(joules(energy, geometry.AreaM2)) == 0, cell, "transport, full-day latent exchange and calving sensible energy applied exactly once")
		}
	}
	return sortedChecks(checks)
}
