package v2audit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

func checkHeat(cell model.Cell, before, after model.CellState, step model.V2CellTrace, airNet, seaNet *big.Int) (*big.Int, *big.Int, error) {
	area := cell.AreaM2
	radiation := step.Radiated
	for _, boundary := range []model.Energy{radiation.AbsorbedSW, radiation.OutgoingLW} {
		if err := canonicalEnergy(boundary, area); err != nil {
			return nil, nil, err
		}
		if energy(boundary, area).Sign() < 0 {
			return nil, nil, fmt.Errorf("negative radiative boundary")
		}
	}
	sw, lw := energy(radiation.AbsorbedSW, area), energy(radiation.OutgoingLW, area)
	old, radiated, final := heatValues(before.Heat), heatValues(radiation.State), heatValues(after.Heat)
	emitted, settled := heatValues(step.Emitted.Day.Latent), heatValues(step.Settled.Day.Latent)
	var initialSum, radiatedSum big.Int
	for _, state := range []model.HeatState{before.Heat, radiation.State, after.Heat} {
		if (cell.BareLandAreaM2() == 0 && state.Land != (model.Energy{})) || (cell.IceSurfaceAreaM2() == 0 && state.Ice != (model.Energy{})) || (cell.OceanAreaM2() == 0 && state.Sea != (model.Energy{})) {
			return nil, nil, fmt.Errorf("sensible heat occupies a surface with no applicable area")
		}
	}
	for index, name := range [4]string{"air", "land", "fixed ice", "sea"} {
		for _, quantity := range []model.Energy{old[index], radiated[index], final[index], emitted[index], settled[index]} {
			if err := canonicalEnergy(quantity, area); err != nil {
				return nil, nil, fmt.Errorf("%s: %w", name, err)
			}
		}
		initialSum.Add(&initialSum, energy(old[index], area))
		radiatedSum.Add(&radiatedSum, energy(radiated[index], area))
	}
	if err := equal("radiated sensible heat", &radiatedSum, add(&initialSum, sw, neg(lw))); err != nil {
		return nil, nil, err
	}
	if err := canonicalEnergy(step.AirAfter, area); err != nil {
		return nil, nil, err
	}
	if err := canonicalEnergy(step.SeaAfter, area); err != nil {
		return nil, nil, err
	}
	checks := []equation{
		{"air face endpoint after evaporation", energy(step.AirAfter, area), add(energy(radiated[0], area), energy(emitted[0], area), airNet)},
		{"sea face endpoint after evaporation", energy(step.SeaAfter, area), add(energy(radiated[3], area), energy(emitted[3], area), seaNet)},
		{"final air sensible heat", energy(final[0], area), add(energy(step.AirAfter, area), neg(energy(emitted[0], area)), energy(settled[0], area))},
		{"final land sensible heat", energy(final[1], area), add(energy(radiated[1], area), energy(settled[1], area))},
		{"final fixed-ice sensible heat", energy(final[2], area), add(energy(radiated[2], area), energy(settled[2], area))},
		{"final sea sensible heat", energy(final[3], area), add(energy(step.SeaAfter, area), neg(energy(emitted[3], area)), energy(settled[3], area))},
	}
	for _, check := range checks {
		if err := equal(check.name, check.got, check.want); err != nil {
			return nil, nil, err
		}
	}
	if err := phaseHeat(step.Emitted.Day, step.Emitted.IceFlux, area, "prepared"); err != nil {
		return nil, nil, err
	}
	if err := phaseHeat(step.Settled.Day, step.Settled.IceFlux, area, "settled"); err != nil {
		return nil, nil, err
	}
	if err := checkEvaporationWindows(step, area); err != nil {
		return nil, nil, err
	}
	if step.Temperature.AirMK < 173_150 || step.Temperature.AirMK > 338_150 {
		return nil, nil, fmt.Errorf("air temperature is outside the locked -100 to +65 Celsius gate")
	}
	return sw, lw, nil
}

func canonicalEnergy(value model.Energy, area int64) error {
	if value.RemJ < 0 || value.RemJ >= area {
		return fmt.Errorf("noncanonical whole-cell heat remainder")
	}
	return nil
}

func phaseHeat(day model.WaterDay, ice model.V2IceFlux, area int64, name string) error {
	f, h := day.Flux, day.Latent
	lv, lf := model.VaporizationJPerKg, model.FusionJPerKg
	ls := lv + lf
	checks := []equation{
		{name + " air condensation heat", energy(h.Air, area), add(product(f.PrecipKg, lv), product(f.SnowfallKg, lf))},
		{name + " bare-land phase heat", energy(h.Land, area), add(neg(product(ice.Bare.LiquidEvapKg, lv)), neg(product(ice.Bare.EvapKg, ls)), neg(product(ice.Bare.MeltKg, lf)), snowHeat(ice.Bare, area))},
		{name + " fixed-ice phase heat", energy(h.Ice, area), add(neg(product(ice.Land.LiquidEvapKg, lv)), neg(product(ice.Shelf.LiquidEvapKg, lv)), neg(product(ice.Land.EvapKg, ls)), neg(product(ice.Shelf.EvapKg, ls)), neg(product(ice.Land.MeltKg, lf)), neg(product(ice.Shelf.MeltKg, lf)), snowHeat(ice.Land, area), snowHeat(ice.Shelf, area))},
		{name + " sea phase heat", energy(h.Sea, area), add(neg(product(f.OceanLiquidEvapKg, lv)), neg(product(f.SeaIceEvapKg, ls)), product(f.SeaFreezeKg, lf), neg(product(f.SeaMeltKg, lf)), energy(ice.IcebergMelt.Sensible, area), neg(product(ice.IcebergMelt.MassKg, lf)), neg(energy(ice.IcebergWarming, area)))},
	}
	for _, check := range checks {
		if err := equal(check.name, check.got, check.want); err != nil {
			return err
		}
	}
	return nil
}

func snowHeat(flux model.V2SnowFlux, area int64) *big.Int {
	return add(energy(flux.EvapCold, area), energy(flux.MeltCold, area), neg(energy(flux.Conduction, area)))
}

func checkEvaporationWindows(step model.V2CellTrace, area int64) error {
	emitted := step.Emitted
	if err := canonicalEnergy(emitted.LandIceEvapHeat, area); err != nil {
		return err
	}
	if err := canonicalEnergy(emitted.NonLandIceEvapHeat, area); err != nil {
		return err
	}
	if err := equal("prepared land/fixed ice split heat", energy(emitted.Day.Latent.Ice, area), add(energy(emitted.LandIceEvapHeat, area), energy(emitted.NonLandIceEvapHeat, area))); err != nil {
		return err
	}
	checks := []struct {
		name  string
		debit *big.Int
		limit model.Energy
	}{
		{"bare land", energy(emitted.Day.Latent.Land, area), step.Radiated.Bounds.LandCooling},
		{"land ice", energy(emitted.LandIceEvapHeat, area), step.Radiated.Bounds.IceCooling},
		{"fixed nonland ice", energy(emitted.NonLandIceEvapHeat, area), step.Radiated.Bounds.NonLandIceCooling},
		{"sea", add(energy(emitted.Day.Latent.Sea, area), neg(product(emitted.Day.Flux.SeaFreezeKg, model.FusionJPerKg)), product(emitted.Day.Flux.SeaMeltKg, model.FusionJPerKg)), step.Radiated.Bounds.SeaCooling},
	}
	for _, check := range checks {
		// V2-03 pays open-water and ice-skin latent heat against separate
		// grants. The old aggregate mixed-layer window cannot fund ice skin.
		if check.name == "sea" && emitted.SplitMarineEvap {
			continue
		}
		if err := canonicalEnergy(check.limit, area); err != nil {
			return err
		}
		limit, debit := energy(check.limit, area), check.debit
		if limit.Sign() < 0 || debit.Sign() > 0 || neg(debit).Cmp(limit) > 0 {
			return fmt.Errorf("prepared %s evaporation exceeded its own cooling allowance", check.name)
		}
	}
	return nil
}

func checkFlora(before, after model.FloraState, day model.FloraDay) error {
	f := day.Flux
	for _, quantity := range []int64{before.LiveKgC, before.DetritusKgC, after.LiveKgC, after.DetritusKgC, f.AssimilationKgC, f.TurnoverKgC, f.RespirationKgC, f.AutotrophicRespirationKgC, f.DetritusRespirationKgC} {
		if quantity < 0 {
			return fmt.Errorf("negative vegetation inventory or transfer")
		}
	}
	if day.State != after {
		return fmt.Errorf("final vegetation differs from its process result")
	}
	checks := []equation{
		{"respiration split", integer(f.RespirationKgC), add(integer(f.AutotrophicRespirationKgC), integer(f.DetritusRespirationKgC))},
		{"live vegetation", integer(after.LiveKgC), add(integer(before.LiveKgC), integer(f.AssimilationKgC), neg(integer(f.TurnoverKgC)), neg(integer(f.AutotrophicRespirationKgC)))},
		{"detritus", integer(after.DetritusKgC), add(integer(before.DetritusKgC), integer(f.TurnoverKgC), neg(integer(f.DetritusRespirationKgC)))},
	}
	for _, check := range checks {
		if err := equal(check.name, check.got, check.want); err != nil {
			return err
		}
	}
	return nil
}
