package grid

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

type heatTally struct {
	ledger            stockLedger
	sw, lw            amount
	vaporIn, vaporOut amount
	latent            [4]amount
}

func extensive(energy model.Energy, area int64) amount {
	return product(energy.Jm2, area).add(units(energy.RemJ))
}

func validRemainder(energy model.Energy, area int64) bool {
	return 0 <= energy.RemJ && energy.RemJ < area
}

func heatPools(heat model.HeatState) [4]model.Energy {
	return [4]model.Energy{heat.Air, heat.Land, heat.Ice, heat.Sea}
}

func waterLatentStock(water model.WaterState) amount {
	return product(water.VaporKg, vaporEnthalpyJPerKg).
		sub(product(water.SnowKg, fusionEnthalpyJPerKg)).
		sub(product(water.SeaIceKg, fusionEnthalpyJPerKg)).
		sub(product(water.NonLandSnowKg, fusionEnthalpyJPerKg))
}

func auditHeat(area int64, before, after model.CellState, radiative model.HeatDay, water model.WaterDay) (heatTally, error) {
	if !validRemainder(radiative.AbsorbedSW, area) || !validRemainder(radiative.OutgoingLW, area) ||
		radiative.AbsorbedSW.Jm2 < 0 || radiative.OutgoingLW.Jm2 < 0 {
		return heatTally{}, fmt.Errorf("invalid shortwave or longwave boundary energy")
	}
	result := heatTally{
		sw:       extensive(radiative.AbsorbedSW, area),
		lw:       extensive(radiative.OutgoingLW, area),
		vaporIn:  product(water.Flux.ImportVaporKg, vaporEnthalpyJPerKg),
		vaporOut: product(water.Flux.ExportVaporKg, vaporEnthalpyJPerKg),
	}

	old, final := heatPools(before.Heat), heatPools(after.Heat)
	radiation, phase := heatPools(radiative.State), heatPools(water.Latent)
	var opening, closing, radiated amount
	for reservoir, name := range [4]string{"air", "land", "land ice", "sea"} {
		if !validRemainder(old[reservoir], area) || !validRemainder(final[reservoir], area) ||
			!validRemainder(radiation[reservoir], area) || !validRemainder(phase[reservoir], area) {
			return heatTally{}, fmt.Errorf("%s heat has a noncanonical remainder", name)
		}
		early := extensive(old[reservoir], area)
		late := extensive(final[reservoir], area)
		postRadiation := extensive(radiation[reservoir], area)
		appliedLatent := extensive(phase[reservoir], area)
		if err := checkTransfer(name+" heat after water exchange", late, postRadiation.add(appliedLatent)); err != nil {
			return heatTally{}, err
		}
		opening = opening.add(early)
		closing = closing.add(late)
		radiated = radiated.add(postRadiation)
		result.latent[reservoir] = appliedLatent
	}
	if err := checkTransfer("sensible heat after coupling to radiation", radiated, opening.add(result.sw).sub(result.lw)); err != nil {
		return heatTally{}, err
	}

	// Vapor is referenced to liquid water (+Lv), and solid water to liquid
	// (−Lf). Water does not carry a separate temperature-dependent sensible
	// energy between cells in this model.
	flux := water.Flux
	airLatent := product(flux.PrecipKg, vaporEnthalpyJPerKg).
		add(product(flux.SnowfallKg, fusionEnthalpyJPerKg))
	landLatent := amount{}.sub(product(flux.LandLiquidEvapKg, vaporEnthalpyJPerKg)).
		sub(product(flux.SnowEvapKg, vaporEnthalpyJPerKg+fusionEnthalpyJPerKg)).
		sub(product(flux.MeltKg, fusionEnthalpyJPerKg)).
		sub(product(flux.NonLandLiquidEvapKg, vaporEnthalpyJPerKg)).
		sub(product(flux.NonLandSnowEvapKg, vaporEnthalpyJPerKg+fusionEnthalpyJPerKg)).
		sub(product(flux.NonLandMeltKg, fusionEnthalpyJPerKg))
	seaLatent := amount{}.sub(product(flux.OceanLiquidEvapKg, vaporEnthalpyJPerKg)).
		sub(product(flux.SeaIceEvapKg, vaporEnthalpyJPerKg+fusionEnthalpyJPerKg)).
		add(product(flux.SeaFreezeKg, fusionEnthalpyJPerKg)).
		sub(product(flux.SeaMeltKg, fusionEnthalpyJPerKg))
	if err := checkTransfer("air latent heat from precipitation", result.latent[0], airLatent); err != nil {
		return heatTally{}, err
	}
	if err := checkTransfer("land and ice latent heat from water phase exchange", result.latent[1].add(result.latent[2]), landLatent); err != nil {
		return heatTally{}, err
	}
	if err := checkTransfer("sea latent heat from water phase exchange", result.latent[3], seaLatent); err != nil {
		return heatTally{}, err
	}

	result.ledger = stockLedger{
		opening: opening.add(waterLatentStock(before.Water)),
		closing: closing.add(waterLatentStock(after.Water)),
		in:      result.sw.add(result.vaporIn),
		out:     result.lw.add(result.vaporOut),
	}
	ledger := result.ledger
	if err := checkTransfer("sensible + latent heat", ledger.closing, ledger.opening.add(ledger.in).sub(ledger.out)); err != nil {
		return heatTally{}, err
	}
	return result, nil
}
