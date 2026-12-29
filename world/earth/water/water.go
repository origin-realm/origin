// Package water advances the cell's water reservoirs without mutating its prior
// state. The clock must transfer each returned runoff flux to the receiving sea
// cell and account for any vapor imported across the modeled boundary.
package water

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	// Manabe bucket field capacity: 150 mm of water equivalent. Only the
	// ice-free land fraction has soil; rain/melt above capacity becomes runoff.
	// https://pcmdi.llnl.gov/mips/amip/home/Documentation/17derf.html
	soilCapacityKgM2 = 150
	oceanLayerKgM2   = 50_000 // 50 m mixed layer, water-equivalent density 1000 kg/m³
	airColumnKgM2    = 10_000 // rounded standard hydrostatic column (p/g)

	freshwaterFreezeMK = 273_150
	// Fixed representative salinity; we do not evolve salt or brine.
	// https://nsidc.org/learn/parts-cryosphere/sea-ice/science-sea-ice
	seawaterFreezeMK = 271_350
)

// Initialize uses near-surface huss as a uniform-column proxy, not a measured
// vapor column. There is no initial snow or sea-ice observation in the bundle;
// they start empty. The soil bucket starts half full (unspecified initial soil
// moisture), and the ocean pool is the active layer, not the entire ocean.
func Initialize(cell model.Cell, first model.Forcing) (model.WaterState, error) {
	if err := validateCell(cell); err != nil {
		return model.WaterState{}, err
	}
	if first.Huss1e7 < 0 || first.Huss1e7 > humidityScale {
		return model.WaterState{}, fmt.Errorf("water: invalid specific humidity %d", first.Huss1e7)
	}
	capacity, err := landCapacity(cell)
	if err != nil {
		return model.WaterState{}, err
	}
	ocean, err := massAtDepth(cell.OceanAreaM2(), oceanLayerKgM2)
	if err != nil {
		return model.WaterState{}, err
	}
	vapor, _, _ := divideProduct(uint64(cell.AreaM2), uint64(first.Huss1e7)*airColumnKgM2, 0, humidityScale)
	return model.WaterState{
		VaporKg:       int64(vapor),
		LandLiquidKg:  capacity / 2,
		OceanLiquidKg: ocean,
	}, nil
}

func validateCell(cell model.Cell) error {
	if cell.AreaM2 <= 0 || cell.AreaM2 >= maxCellAreaM2 ||
		cell.LandPPM < 0 || cell.LandPPM > ppm ||
		cell.IcePPM < 0 || cell.IcePPM > ppm {
		return fmt.Errorf("water: invalid cell area or surface fractions")
	}
	if cell.JointKnown {
		remaining := cell.AreaM2
		for _, surface := range [...]int64{cell.LandIceM2, cell.LandNoIceM2, cell.NonLandIceM2, cell.OpenSeaM2} {
			if surface < 0 || surface > remaining {
				return fmt.Errorf("water: invalid joint surface areas")
			}
			remaining -= surface
		}
		if remaining != 0 {
			return fmt.Errorf("water: joint surfaces do not cover the cell")
		}
	}
	return nil
}

func validateState(cell model.Cell, prior model.WaterState) error {
	if prior.VaporKg < 0 || prior.SnowKg < 0 || prior.NonLandSnowKg < 0 || prior.LandLiquidKg < 0 ||
		prior.OceanLiquidKg < 0 || prior.SeaIceKg < 0 ||
		prior.PrecipRem < 0 || prior.PrecipRem >= fluxScale ||
		prior.SnowfallRem < 0 || prior.SnowfallRem >= fluxScale ||
		prior.EvapRem <= -fluxScale || prior.EvapRem >= fluxScale {
		return fmt.Errorf("water: invalid prior inventory or flux remainder")
	}
	if (cell.LandAreaM2() == 0 && (prior.SnowKg != 0 || prior.LandLiquidKg != 0)) ||
		(cell.OceanAreaM2() == 0 && prior.OceanLiquidKg != 0) ||
		(fixedCoverArea(cell) == 0 && prior.NonLandSnowKg != 0) ||
		(openOceanArea(cell) == 0 && prior.SeaIceKg != 0) {
		return fmt.Errorf("water: prior inventory occupies an absent surface")
	}
	return nil
}

func landCapacity(cell model.Cell) (int64, error) {
	return massAtDepth(cell.BareLandAreaM2(), soilCapacityKgM2)
}

func fixedCoverArea(cell model.Cell) int64 {
	if cell.JointKnown {
		return cell.NonLandIceM2
	}
	return 0
}

func openOceanArea(cell model.Cell) int64 {
	return cell.OceanAreaM2() - fixedCoverArea(cell)
}

// exposedShares differences of two area prefixes preserve the exact whole-cell
// quantity, limit the rounding distortion of any surface to <1 kg, and never
// direct precipitation or vapor exchange to an absent surface.
func exposedShares(cell model.Cell, mass int64) (land, fixed, openSea int64) {
	landArea := cell.LandAreaM2()
	land = areaShare(mass, landArea, cell.AreaM2)
	landAndFixed := areaShare(mass, landArea+fixedCoverArea(cell), cell.AreaM2)
	return land, landAndFixed - land, mass - landAndFixed
}

// Step deposits precipitation, exchanges surface vapor, spends only available
// sensible heat on melt/freeze, and removes overflow from the land bucket.
// Internal vapor is used first. Where it is insufficient to realize the forcing,
// gated boundary imports supply the remainder: this is not modeled wind transport.
//
// PrecipRem carries the liquid component of precipitation; SnowfallRem is the
// solid component. Area partition truncates each selected side by at most one
// kilogram per division and assigns the entire remainder to the complement.
func Step(cell model.Cell, forcing model.Forcing, temp model.Temperatures, prior model.WaterState, bounds model.WaterHeatBounds) (model.WaterDay, error) {
	if err := validateCell(cell); err != nil {
		return model.WaterDay{}, err
	}
	if err := validateState(cell, prior); err != nil {
		return model.WaterDay{}, err
	}
	if err := validateBounds(bounds, cell.AreaM2); err != nil {
		return model.WaterDay{}, err
	}
	capacity, err := landCapacity(cell)
	if err != nil {
		return model.WaterDay{}, err
	}
	day := model.WaterDay{State: prior, LandCapacityKg: capacity}
	if err := precipitate(cell, forcing, &day); err != nil {
		return model.WaterDay{}, err
	}
	if err := exchangeAndPhase(cell, forcing, temp, bounds, &day); err != nil {
		return model.WaterDay{}, err
	}
	day.Flux.RunoffKg = max(0, day.State.LandLiquidKg-capacity)
	day.State.LandLiquidKg -= day.Flux.RunoffKg
	return day, nil
}

func precipitate(cell model.Cell, forcing model.Forcing, day *model.WaterDay) error {
	rain, snow, excess, err := precipitationRequest(forcing, cell.AreaM2, &day.State)
	if err != nil {
		return err
	}
	day.Flux.SnowExcessRate = excess
	amount := rain
	if err := addMass(&amount, snow); err != nil {
		return err
	}
	if err := useVapor(day, amount); err != nil {
		return err
	}
	return depositPrecipitation(cell, rain, snow, day)
}

func precipitationRequest(forcing model.Forcing, area int64, state *model.WaterState) (rain, snow int64, excess int32, err error) {
	if forcing.PR < 0 || forcing.PRSN < 0 {
		return 0, 0, 0, fmt.Errorf("water: negative precipitation forcing")
	}
	solidRate := min(forcing.PR, forcing.PRSN)
	rain, rainRemainder, err := rateMass(forcing.PR-solidRate, area, state.PrecipRem)
	if err != nil {
		return 0, 0, 0, err
	}
	snow, snowRemainder, err := rateMass(solidRate, area, state.SnowfallRem)
	if err != nil {
		return 0, 0, 0, err
	}
	state.PrecipRem, state.SnowfallRem = rainRemainder, snowRemainder
	return rain, snow, forcing.PRSN - solidRate, nil
}

// depositPrecipitation distributes already-funded rain and snowfall and pays
// their condensation/deposition heat to the atmosphere.
func depositPrecipitation(cell model.Cell, rain, snow int64, day *model.WaterDay) error {
	state, flux := &day.State, &day.Flux
	flux.PrecipKg, flux.SnowfallKg = rain, snow
	if err := addMass(&flux.PrecipKg, snow); err != nil {
		return err
	}

	flux.LandRainKg, flux.NonLandRainKg, flux.SeaRainKg = exposedShares(cell, rain)
	flux.LandSnowfallKg, flux.NonLandSnowfallKg, flux.SeaSnowfallKg = exposedShares(cell, snow)
	if err := addMass(&state.LandLiquidKg, flux.LandRainKg); err != nil {
		return err
	}
	if err := addMass(&state.SnowKg, flux.LandSnowfallKg); err != nil {
		return err
	}
	if err := addMass(&state.OceanLiquidKg, flux.SeaRainKg); err != nil {
		return err
	}
	// Snow on fixed non-land ice sits on that cover, not in floating sea ice.
	// Rain on the cover drains with its meltwater later in the step.
	if err := addMass(&state.NonLandSnowKg, flux.NonLandSnowfallKg); err != nil {
		return err
	}
	// Solid precipitation over exposed sea joins the floating water reservoir,
	// including snow on sea ice. Warm ocean may melt it in the same day.
	if err := addMass(&state.SeaIceKg, flux.SeaSnowfallKg); err != nil {
		return err
	}
	return addLatent(&day.Latent.Air, rain, snow, cell.AreaM2)
}

func useVapor(day *model.WaterDay, amount int64) error {
	take := min(day.State.VaporKg, amount)
	day.State.VaporKg -= take
	return addMass(&day.Flux.ImportVaporKg, amount-take)
}
