package grid

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

func waterTotal(state model.WaterState) amount {
	return units(state.VaporKg).add(units(state.SnowKg)).add(units(state.LandLiquidKg)).
		add(units(state.OceanLiquidKg)).add(units(state.SeaIceKg)).add(units(state.NonLandSnowKg))
}

func validWater(state model.WaterState) bool {
	return state.VaporKg >= 0 && state.SnowKg >= 0 && state.LandLiquidKg >= 0 &&
		state.OceanLiquidKg >= 0 && state.SeaIceKg >= 0 && state.NonLandSnowKg >= 0 &&
		state.PrecipRem >= 0 && state.PrecipRem < waterRateScale &&
		state.SnowfallRem >= 0 && state.SnowfallRem < waterRateScale &&
		state.EvapRem > -waterRateScale && state.EvapRem < waterRateScale
}

func auditWater(area int64, before, after model.WaterState, forcing model.Forcing, flux model.WaterFlux, runoffIn int64) (stockLedger, error) {
	if !validWater(before) || !validWater(after) {
		return stockLedger{}, fmt.Errorf("invalid water stock or forcing integration remainder")
	}
	if flux.PrecipKg < 0 || flux.SnowfallKg < 0 || flux.LandRainKg < 0 || flux.SeaRainKg < 0 ||
		flux.LandSnowfallKg < 0 || flux.SeaSnowfallKg < 0 || flux.MeltKg < 0 || flux.SeaFreezeKg < 0 ||
		flux.SeaMeltKg < 0 || flux.ImportVaporKg < 0 || flux.ExportVaporKg < 0 || flux.SnowExcessRate < 0 ||
		flux.NonLandRainKg < 0 || flux.NonLandSnowfallKg < 0 || flux.NonLandMeltKg < 0 || flux.NonLandDrainKg < 0 {
		return stockLedger{}, fmt.Errorf("negative water transfer (only surface vapor exchange can reverse)")
	}
	if err := auditWaterRates(area, before, after, forcing, flux); err != nil {
		return stockLedger{}, err
	}

	precip, solid := units(flux.PrecipKg), units(flux.SnowfallKg)
	landRain, seaRain := units(flux.LandRainKg), units(flux.SeaRainKg)
	landSnow, seaSnow := units(flux.LandSnowfallKg), units(flux.SeaSnowfallKg)
	coverRain, coverSnow := units(flux.NonLandRainKg), units(flux.NonLandSnowfallKg)
	evap := units(flux.EvaporationKg)
	landEvap, snowEvap := units(flux.LandLiquidEvapKg), units(flux.SnowEvapKg)
	oceanEvap, seaIceEvap := units(flux.OceanLiquidEvapKg), units(flux.SeaIceEvapKg)
	coverSnowEvap, coverRainEvap := units(flux.NonLandSnowEvapKg), units(flux.NonLandLiquidEvapKg)
	melt, seaFreeze, seaMelt := units(flux.MeltKg), units(flux.SeaFreezeKg), units(flux.SeaMeltKg)
	vaporIn, vaporOut := units(flux.ImportVaporKg), units(flux.ExportVaporKg)
	runoffOut := units(flux.RunoffKg)
	coverMelt, coverDrain := units(flux.NonLandMeltKg), units(flux.NonLandDrainKg)

	checks := [...]struct {
		name             string
		actual, expected amount
	}{
		{"solid precipitation split", solid, landSnow.add(seaSnow).add(coverSnow)},
		{"liquid precipitation split", precip.sub(solid), landRain.add(seaRain).add(coverRain)},
		{"signed vapor exchange split", evap, landEvap.add(snowEvap).add(oceanEvap).add(seaIceEvap).add(coverRainEvap).add(coverSnowEvap)},
		{"fixed nonland cover drainage", coverDrain, coverRain.add(coverMelt).sub(coverRainEvap)},
		{"vapor inventory", units(after.VaporKg), units(before.VaporKg).add(vaporIn).sub(vaporOut).sub(precip).add(evap)},
		{"land snow inventory", units(after.SnowKg), units(before.SnowKg).add(landSnow).sub(melt).sub(snowEvap)},
		{"land liquid inventory", units(after.LandLiquidKg), units(before.LandLiquidKg).add(landRain).add(melt).sub(landEvap).sub(runoffOut)},
		{"sea liquid inventory", units(after.OceanLiquidKg), units(before.OceanLiquidKg).add(seaRain).sub(oceanEvap).sub(seaFreeze).add(seaMelt).add(units(runoffIn)).add(coverDrain)},
		{"sea ice inventory", units(after.SeaIceKg), units(before.SeaIceKg).add(seaSnow).sub(seaIceEvap).add(seaFreeze).sub(seaMelt)},
		{"fixed nonland snow inventory", units(after.NonLandSnowKg), units(before.NonLandSnowKg).add(coverSnow).sub(coverMelt).sub(coverSnowEvap)},
	}
	for _, check := range checks {
		if err := checkTransfer(check.name, check.actual, check.expected); err != nil {
			return stockLedger{}, err
		}
	}
	// Runoff is internal at whole-world scope. Per-cell debits and credits
	// above must match the actual destination before global cancellation.
	return stockLedger{opening: waterTotal(before), closing: waterTotal(after), in: vaporIn, out: vaporOut}, nil
}

func auditWaterRates(area int64, before, after model.WaterState, forcing model.Forcing, flux model.WaterFlux) error {
	if forcing.PR < 0 || forcing.PRSN < 0 || flux.SnowfallKg > flux.PrecipKg {
		return fmt.Errorf("invalid precipitation rate or rain/snow split")
	}
	snowRate := min(forcing.PRSN, forcing.PR)
	rainRate := forcing.PR - snowRate
	if flux.SnowExcessRate != forcing.PRSN-snowRate {
		return fmt.Errorf("excess snow forcing differs from raw prsn − min(prsn, pr)")
	}
	requested, applied := flux.RequestedEvapKg, flux.EvaporationKg
	if applied < min(0, requested) || applied > max(0, requested) {
		return fmt.Errorf("applied vapor exchange %d kg falls outside the signed %d kg request", applied, requested)
	}
	rates := [...]struct {
		name                    string
		rate                    int32
		previous, next, request int64
	}{
		{"rain forcing integration", rainRate, before.PrecipRem, after.PrecipRem, flux.PrecipKg - flux.SnowfallKg},
		{"snow forcing integration", snowRate, before.SnowfallRem, after.SnowfallRem, flux.SnowfallKg},
		{"vapor exchange forcing integration", forcing.Evap, before.EvapRem, after.EvapRem, requested},
	}
	for _, quantity := range rates {
		// This independently checks the rate equation; no call to the
		// component's quotient/remainder function or reconstruction from
		// the applied (potentially limited) surface flux.
		integral := product(int64(quantity.rate)*model.SecondsPerDay, area).add(units(quantity.previous))
		recorded := product(quantity.request, waterRateScale).add(units(quantity.next))
		if err := checkTransfer(quantity.name, recorded, integral); err != nil {
			return err
		}
		if quantity.next != 0 && (quantity.next < 0) != (integral.hi < 0) {
			return fmt.Errorf("%s: remainder is not the sign of the exact integral", quantity.name)
		}
	}
	return nil
}
