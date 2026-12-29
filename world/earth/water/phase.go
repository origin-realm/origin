package water

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	fusion       = model.FusionJPerKg
	vaporization = model.VaporizationJPerKg
	sublimation  = vaporization + fusion
)

type surface struct {
	solid, liquid   *int64
	cold            *model.Energy // V2-only independent sensible heat of active snow
	iceFlux         *model.V2SnowFlux
	heat, cooling   model.Energy
	allowLiquidEvap bool
}

type columnSurfaces struct {
	day                   *model.WaterDay
	bareSnow, iceSnow     int64
	coverLiquid           int64
	iceMelt               int64
	marineHandled         bool
	marineEvap            *model.V2MarineEvap
	marineEvapGrants      model.MarineEvapGrants
	land, ice, fixed, sea surface
}

func newColumnSurfaces(day *model.WaterDay, iceSnow int64, bounds model.WaterHeatBounds) *columnSurfaces {
	state := &day.State
	column := &columnSurfaces{
		day: day, iceSnow: iceSnow, bareSnow: state.SnowKg - iceSnow,
		coverLiquid: day.Flux.NonLandRainKg,
	}
	column.land = surface{solid: &column.bareSnow, liquid: &state.LandLiquidKg, cooling: bounds.LandCooling, allowLiquidEvap: true}
	column.ice = surface{solid: &column.iceSnow, liquid: &state.LandLiquidKg, cooling: bounds.IceCooling}
	column.fixed = surface{solid: &state.NonLandSnowKg, liquid: &column.coverLiquid, cooling: bounds.NonLandIceCooling}
	column.sea = surface{solid: &state.SeaIceKg, liquid: &state.OceanLiquidKg, cooling: bounds.SeaCooling, allowLiquidEvap: true}
	return column
}

func landIceShare(cell model.Cell, mass int64) int64 {
	land := cell.LandAreaM2()
	return areaShare(mass, land-cell.BareLandAreaM2(), land)
}

func exchangeAndPhase(cell model.Cell, forcing model.Forcing, temp model.Temperatures, bounds model.WaterHeatBounds, day *model.WaterDay) error {
	state, flux := &day.State, &day.Flux
	request, remainder, err := rateMass(forcing.Evap, cell.AreaM2, state.EvapRem)
	if err != nil {
		return err
	}
	state.EvapRem = remainder
	flux.RequestedEvapKg = request

	// Temporary snow is one stored land inventory, area-mixed each day across
	// bare land and fixed ice. Each share spends its own surface's sensible
	// heat. Fixed ice is a mask, not an untracked source of sublimation.
	column := newColumnSurfaces(day, landIceShare(cell, state.SnowKg), bounds)
	if err := column.exchange(cell, temp, request); err != nil {
		return err
	}
	if flux.EvaporationKg >= 0 {
		if err := addMass(&state.VaporKg, flux.EvaporationKg); err != nil {
			return err
		}
	} else if err := useVapor(day, -flux.EvaporationKg); err != nil {
		return err
	}
	return column.finish(cell, bounds)
}

func (c *columnSurfaces) exchange(cell model.Cell, temp model.Temperatures, request int64) error {
	area := cell.AreaM2
	sign := int64(1)
	if request < 0 {
		sign = -1
	}
	landRequest, fixedRequest, seaRequest := exposedShares(cell, request*sign)
	iceRequest := landIceShare(cell, landRequest)
	landLiquid, landSolid, err := c.land.exchange(sign*(landRequest-iceRequest), temp.LandMK < freshwaterFreezeMK, area)
	if err != nil {
		return err
	}
	iceLiquid, iceSolid, err := c.ice.exchange(sign*iceRequest, temp.IceMK < freshwaterFreezeMK, area)
	if err != nil {
		return err
	}
	fixedLiquid, fixedSolid, err := c.fixed.exchange(sign*fixedRequest, temp.IceMK < freshwaterFreezeMK, area)
	if err != nil {
		return err
	}
	var seaLiquid, seaSolid int64
	if c.marineEvap != nil {
		seaLiquid, seaSolid, err = c.exchangeMarine(cell, temp, sign*seaRequest)
	} else {
		seaLiquid, seaSolid, err = c.sea.exchange(sign*seaRequest, temp.SeaMK < seawaterFreezeMK, area)
	}
	if err != nil {
		return err
	}
	flux := &c.day.Flux
	flux.LandLiquidEvapKg, flux.SnowEvapKg = landLiquid+iceLiquid, landSolid+iceSolid
	flux.NonLandLiquidEvapKg, flux.NonLandSnowEvapKg = fixedLiquid, fixedSolid
	flux.OceanLiquidEvapKg, flux.SeaIceEvapKg = seaLiquid, seaSolid
	flux.EvaporationKg = flux.LandLiquidEvapKg + flux.SnowEvapKg + fixedLiquid + fixedSolid + seaLiquid + seaSolid
	return nil
}

func (c *columnSurfaces) finish(cell model.Cell, bounds model.WaterHeatBounds) error {
	area := cell.AreaM2
	state, flux := &c.day.State, &c.day.Flux
	landMelt, err := c.land.meltLand(bounds.LandMelt, area)
	if err != nil {
		return err
	}
	iceMelt, err := c.ice.meltLand(bounds.IceMelt, area)
	if err != nil {
		return err
	}
	c.iceMelt = iceMelt
	flux.MeltKg = landMelt + iceMelt
	flux.NonLandMeltKg, err = c.fixed.meltLand(bounds.NonLandIceMelt, area)
	if err != nil {
		return err
	}
	// Rain, warm dew and melt on the fixed non-land cover leave it as liquid
	// freshwater and enter the underlying cell's sea in the same day.
	flux.NonLandDrainKg = c.coverLiquid
	if err := addMass(&state.OceanLiquidKg, c.coverLiquid); err != nil {
		return err
	}
	if openArea := openOceanArea(cell); openArea > 0 && !c.marineHandled {
		exposedLayer, err := massAtDepth(openArea, oceanLayerKgM2)
		if err != nil {
			return err
		}
		// A tiny opening does not expose the mixed-layer water beneath the
		// fixed cover to freezing into dynamic sea ice. Deposited snow can
		// still enter the floating pool through its exposed area.
		freezeCapacity := max(0, exposedLayer-state.SeaIceKg)
		if err := c.sea.phaseSea(bounds, area, freezeCapacity, flux); err != nil {
			return err
		}
	}
	return c.capture(area)
}

func (c *columnSurfaces) capture(area int64) error {
	state, latent := &c.day.State, &c.day.Latent
	state.SnowKg = c.bareSnow
	if err := addMass(&state.SnowKg, c.iceSnow); err != nil {
		return err
	}
	latent.Land, latent.Sea = c.land.heat, c.sea.heat
	var err error
	latent.Ice, err = model.AddEnergy(c.ice.heat, c.fixed.heat, area)
	return err
}

// exchange uses the local phase: upward flux takes snow/ice first and liquid
// second, limited by both available water and heat above the modeled minimum.
// A downward flux is frost on a cold surface and liquid dew otherwise.
func (s *surface) exchange(request int64, cold bool, area int64) (liquid, solid int64, err error) {
	switch {
	case request < 0:
		if cold {
			solid = request
			err = addMass(s.solid, -solid)
		} else {
			liquid = request
			err = addMass(s.liquid, -liquid)
		}
		if err != nil {
			return 0, 0, err
		}
		if s.iceFlux != nil {
			s.iceFlux.EvapKg, s.iceFlux.LiquidEvapKg = solid, liquid
		}
	case request > 0:
		solid, solidCold, err := s.warmSolid(request, s.cooling, sublimation, area)
		if err != nil {
			return 0, 0, err
		}
		s.heat = solidCold
		if s.allowLiquidEvap && solid < request {
			sublimationHeat, err := model.EnergyProduct(-solid, sublimation, area)
			if err != nil {
				return 0, 0, err
			}
			remaining, err := model.AddEnergy(s.cooling, sublimationHeat, area)
			if err != nil {
				return 0, 0, err
			}
			remaining, err = model.AddEnergy(remaining, solidCold, area)
			if err != nil {
				return 0, 0, err
			}
			limit, err := model.MassFromEnergy(remaining, vaporization, area)
			if err != nil {
				return 0, 0, err
			}
			liquid = min(request-solid, *s.liquid, limit)
			*s.liquid -= liquid
		}
		if s.iceFlux != nil {
			s.iceFlux.EvapKg, s.iceFlux.LiquidEvapKg, s.iceFlux.EvapCold = solid, liquid, solidCold
		}
		return liquid, solid, addLatent(&s.heat, -liquid, -solid, area)
	}
	return liquid, solid, addLatent(&s.heat, -liquid, -solid, area)
}

// meltLand debits evaporative cooling before spending the warm-side window.
// Deposition heat becomes available to the next day's land-melt window; no
// cold-side temperature deficit is inferred from a rounded mK value.
func (s *surface) meltLand(allowance model.Energy, area int64) (int64, error) {
	if s.heat.Jm2 < 0 || (s.cold != nil && allowance != (model.Energy{})) {
		var err error
		allowance, err = model.AddEnergy(allowance, s.heat, area)
		if err != nil {
			return 0, err
		}
	}
	if s.cold != nil {
		if allowance.Jm2 < 0 {
			return 0, nil
		}
		mass, cold, err := s.warmSolid(*s.solid, allowance, fusion, area)
		if err != nil {
			return 0, err
		}
		if err := addMass(s.liquid, mass); err != nil {
			return 0, err
		}
		s.heat, err = model.AddEnergy(s.heat, cold, area)
		if err != nil {
			return 0, err
		}
		s.iceFlux.MeltKg, s.iceFlux.MeltCold = mass, cold
		return mass, addHeat(&s.heat, -mass, fusion, area)
	}
	return s.changePhase(allowance, false, *s.solid, area)
}

// warmSolid removes the amount payable by the heat window, including any
// independent cold sensible heat carried by its share of active snow. The
// returned nonpositive cold heat is an additional sensible cost to the source.
func (s *surface) warmSolid(request int64, allowance model.Energy, phaseCost, area int64) (int64, model.Energy, error) {
	if request == 0 || *s.solid == 0 {
		return 0, model.Energy{}, nil
	}
	if s.cold == nil {
		limit, err := model.MassFromEnergy(allowance, phaseCost, area)
		if err != nil {
			return 0, model.Energy{}, err
		}
		amount := min(request, *s.solid, limit)
		*s.solid -= amount
		return amount, model.Energy{}, nil
	}
	stock := IceStock{MassKg: *s.solid, Sensible: *s.cold}
	remaining, removed, _, err := WarmPhaseIceStock(stock, allowance, phaseCost, area)
	if err != nil {
		return 0, model.Energy{}, err
	}
	if removed.MassKg > request {
		remaining, removed, err = SplitIceStock(stock, request, area)
		if err != nil {
			return 0, model.Energy{}, err
		}
	}
	*s.solid, *s.cold = remaining.MassKg, remaining.Sensible
	return removed.MassKg, removed.Sensible, nil
}

func (s *surface) phaseSea(bounds model.WaterHeatBounds, area, freezeCapacity int64, flux *model.WaterFlux) error {
	balance, err := model.AddEnergy(bounds.SeaMelt, negate(bounds.SeaFreeze, area), area)
	if err != nil {
		return err
	}
	balance, err = model.AddEnergy(balance, s.heat, area)
	if err != nil {
		return err
	}
	if balance.Jm2 < 0 {
		flux.SeaFreezeKg, err = s.changePhase(negate(balance, area), true, freezeCapacity, area)
	} else {
		flux.SeaMeltKg, err = s.changePhase(balance, false, *s.solid, area)
	}
	return err
}

func (s *surface) changePhase(allowance model.Energy, freeze bool, capacity, area int64) (int64, error) {
	if allowance.Jm2 < 0 {
		return 0, nil
	}
	from, to, direction := s.solid, s.liquid, int64(-1)
	if freeze {
		from, to, direction = to, from, 1
	}
	if capacity == 0 || *from == 0 || (allowance == model.Energy{}) {
		return 0, nil
	}
	limit, err := model.MassFromEnergy(allowance, fusion, area)
	if err != nil {
		return 0, err
	}
	amount := min(*from, limit, capacity)
	if err := addMass(to, amount); err != nil {
		return 0, err
	}
	*from -= amount
	return amount, addHeat(&s.heat, direction*amount, fusion, area)
}

// Phase enthalpies relative to liquid water: vapor +Lv, solid -Lf.
// Sensible credits are signed opposite the local phase enthalpy change.
func addLatent(heat *model.Energy, liquid, solid, area int64) error {
	if err := addHeat(heat, liquid, vaporization, area); err != nil {
		return err
	}
	return addHeat(heat, solid, sublimation, area)
}

func addHeat(heat *model.Energy, mass, coefficient, area int64) error {
	if mass == 0 {
		return nil
	}
	delta, err := model.EnergyProduct(mass, coefficient, area)
	if err != nil {
		return err
	}
	*heat, err = model.AddEnergy(*heat, delta, area)
	return err
}

func negate(e model.Energy, area int64) model.Energy {
	if e.RemJ == 0 {
		return model.Energy{Jm2: -e.Jm2}
	}
	return model.Energy{Jm2: -(e.Jm2 + 1), RemJ: area - e.RemJ}
}

func validateBounds(bounds model.WaterHeatBounds, area int64) error {
	for _, e := range [...]model.Energy{
		bounds.LandMelt, bounds.IceMelt, bounds.NonLandIceMelt, bounds.SeaMelt, bounds.SeaFreeze,
		bounds.LandCooling, bounds.IceCooling, bounds.NonLandIceCooling, bounds.SeaCooling,
	} {
		if e.Jm2 < 0 || e.RemJ < 0 || e.RemJ >= area {
			return fmt.Errorf("water: invalid sensible heat window")
		}
	}
	if (bounds.SeaMelt != model.Energy{}) && (bounds.SeaFreeze != model.Energy{}) {
		return fmt.Errorf("water: sea heat window cannot simultaneously be above and below freezing")
	}
	return nil
}
