package water

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

// PrepareV2 integrates the original signed rates once and funds upward vapor
// exchange from opening surface stocks and the post-radiation cooling windows.
// No same-day precipitation, dew or melt can fund evaporation in this phase.
// The clock transports the resulting whole-cell VaporKg before calling SettleV2.
func PrepareV2(cell model.Cell, forcing model.Forcing, temp model.Temperatures, prior model.WaterState, bounds model.WaterHeatBounds) (model.WaterV2Prepared, error) {
	return prepareV2(cell, forcing, temp, prior, nil, bounds, nil)
}

// PrepareV2WithIce is the complete V2 law. The native initial water stock has
// no active snow, so the V2 ice state starts at its intentional zero value.
func PrepareV2WithIce(cell model.Cell, forcing model.Forcing, temp model.Temperatures, prior model.V2CellState, bounds model.WaterHeatBounds) (model.WaterV2Prepared, error) {
	return prepareV2(cell, forcing, temp, prior.Physical.Water, &prior.Ice, bounds, nil)
}

func prepareV2(cell model.Cell, forcing model.Forcing, temp model.Temperatures, prior model.WaterState,
	ice *model.V2IceState, bounds model.WaterHeatBounds, marine *model.MarineEvapGrants) (model.WaterV2Prepared, error) {
	if err := validateCell(cell); err != nil {
		return model.WaterV2Prepared{}, err
	}
	if err := validateState(cell, prior); err != nil {
		return model.WaterV2Prepared{}, err
	}
	if err := validateBounds(bounds, cell.AreaM2); err != nil {
		return model.WaterV2Prepared{}, err
	}
	capacity, err := landCapacity(cell)
	if err != nil {
		return model.WaterV2Prepared{}, err
	}
	prepared := model.WaterV2Prepared{Day: model.WaterDay{State: prior, LandCapacityKg: capacity}}
	rain, snow, excess, err := precipitationRequest(forcing, cell.AreaM2, &prepared.Day.State)
	if err != nil {
		return model.WaterV2Prepared{}, err
	}
	evap, remainder, err := rateMass(forcing.Evap, cell.AreaM2, prior.EvapRem)
	if err != nil {
		return model.WaterV2Prepared{}, err
	}
	prepared.Day.Flux.SnowExcessRate = excess
	prepared.Day.Flux.RequestedEvapKg = evap
	prepared.Day.State.EvapRem = remainder
	prepared.Requested = model.WaterV2Demand{
		RainKg: rain, SnowKg: snow, DewKg: max(0, -evap), EvapKg: max(0, evap),
	}
	if marine != nil {
		prepared.MarineEvap, err = marineEvapRequest(cell, prior, evap, *marine)
		if err != nil {
			return model.WaterV2Prepared{}, err
		}
		prepared.SplitMarineEvap, prepared.MarineEvapGrants = true, *marine
	}
	prepared.LandIceSnowKg = landIceShare(cell, prior.SnowKg)
	if ice != nil {
		if err := validateV2Ice(cell, prior, *ice); err != nil {
			return model.WaterV2Prepared{}, err
		}
		prepared.HasIce = true
		prepared.Ice = *ice
		prepared.LandIceSnowKg = ice.LandIceSnowKg
	}
	if evap <= 0 {
		return prepared, nil
	}
	column := newColumnSurfaces(&prepared.Day, prepared.LandIceSnowKg, bounds)
	if prepared.SplitMarineEvap {
		column.marineEvap, column.marineEvapGrants = &prepared.MarineEvap, prepared.MarineEvapGrants
	}
	if prepared.HasIce {
		column.bindSnowHeat(&prepared.Ice, &prepared.IceFlux)
	}
	if err := column.exchange(cell, temp, evap); err != nil {
		return model.WaterV2Prepared{}, err
	}
	prepared.Paid.EvapKg = prepared.Day.Flux.EvaporationKg
	if err := addMass(&prepared.Day.State.VaporKg, prepared.Paid.EvapKg); err != nil {
		return model.WaterV2Prepared{}, err
	}
	if err := column.capture(cell.AreaM2); err != nil {
		return model.WaterV2Prepared{}, err
	}
	prepared.LandIceSnowKg = column.iceSnow
	prepared.LandIceEvapHeat, prepared.NonLandIceEvapHeat = column.ice.heat, column.fixed.heat
	if prepared.HasIce {
		prepared.Ice.LandIceSnowKg = column.iceSnow
		prepared.Ice.LandPersistentSnowKg = max(0, ice.LandPersistentSnowKg-(ice.LandIceSnowKg-column.iceSnow))
		prepared.Ice.ShelfPersistentSnowKg = max(0, ice.ShelfPersistentSnowKg-(prior.NonLandSnowKg-prepared.Day.State.NonLandSnowKg))
	}
	return prepared, nil
}

// SettleV2 uses only the vapor actually present after the clock has settled all
// face exchanges. Latent includes the debits in PrepareV2 and must be applied
// only once to the heat state. Vapor transport itself carries phase enthalpy;
// it is not a sensible heat credit.
func SettleV2(cell model.Cell, temp model.Temperatures, bounds model.WaterHeatBounds, prepared model.WaterV2Prepared, vaporAfterTransport int64, params model.V2WaterParams) (model.WaterV2Result, error) {
	if err := validateCell(cell); err != nil {
		return model.WaterV2Result{}, err
	}
	if err := validateState(cell, prepared.Day.State); err != nil {
		return model.WaterV2Result{}, err
	}
	if err := validateBounds(bounds, cell.AreaM2); err != nil {
		return model.WaterV2Result{}, err
	}
	if vaporAfterTransport < 0 || prepared.LandIceSnowKg < 0 || prepared.LandIceSnowKg > prepared.Day.State.SnowKg {
		return model.WaterV2Result{}, fmt.Errorf("water: invalid post-transport vapor or prepared land ice snow")
	}
	request := prepared.Requested
	result := model.WaterV2Result{Day: prepared.Day, Requested: request, Ice: prepared.Ice,
		IceFlux: prepared.IceFlux, MarineEvap: prepared.MarineEvap}
	if prepared.HasIce {
		if err := validateV2Ice(cell, prepared.Day.State, prepared.Ice); err != nil {
			return model.WaterV2Result{}, err
		}
		if params.DayOfYear < 1 || params.DayOfYear > 365 || prepared.LandIceSnowKg != prepared.Ice.LandIceSnowKg {
			return model.WaterV2Result{}, fmt.Errorf("water: invalid V2 ice day or inconsistent snow split")
		}
	}
	paid, err := fundCondensation(request, prepared.Paid.EvapKg, vaporAfterTransport)
	if err != nil {
		return model.WaterV2Result{}, err
	}
	result.Paid = paid
	result.Unmet = model.WaterV2Demand{
		RainKg: request.RainKg - paid.RainKg,
		SnowKg: request.SnowKg - paid.SnowKg,
		DewKg:  request.DewKg - paid.DewKg,
		EvapKg: request.EvapKg - paid.EvapKg,
	}
	day := &result.Day
	day.State.VaporKg = vaporAfterTransport - paid.RainKg - paid.SnowKg - paid.DewKg
	if err := depositPrecipitation(cell, paid.RainKg, paid.SnowKg, day); err != nil {
		return model.WaterV2Result{}, err
	}

	// Existing bare-land and ice shares already paid separate evaporation
	// debits. Only newly deposited snow is apportioned at this boundary.
	newIceSnow := landIceShare(cell, day.Flux.LandSnowfallKg)
	iceSnow := prepared.LandIceSnowKg + newIceSnow
	column := newColumnSurfaces(day, iceSnow, bounds)
	column.marineHandled = prepared.MarineHandled
	if prepared.SplitMarineEvap {
		column.marineEvap, column.marineEvapGrants = &result.MarineEvap, prepared.MarineEvapGrants
	}
	column.land.heat = day.Latent.Land
	column.ice.heat = prepared.LandIceEvapHeat
	column.fixed.heat = prepared.NonLandIceEvapHeat
	column.sea.heat = day.Latent.Sea
	if prepared.HasIce {
		result.IceFlux.Bare.SnowfallKg = day.Flux.LandSnowfallKg - newIceSnow
		result.IceFlux.Land.SnowfallKg = newIceSnow
		result.IceFlux.Shelf.SnowfallKg = day.Flux.NonLandSnowfallKg
		column.bindSnowHeat(&result.Ice, &result.IceFlux)
	}
	if paid.DewKg != 0 {
		// A sign change within a day is not in the forcing. Thus this cannot
		// overwrite an actual positive evaporation from PrepareV2.
		if err := column.exchange(cell, temp, -paid.DewKg); err != nil {
			return model.WaterV2Result{}, err
		}
	}
	if prepared.HasIce {
		if err := column.conditionActiveSnow(cell, temp); err != nil {
			return model.WaterV2Result{}, err
		}
	}
	if err := column.finish(cell, bounds); err != nil {
		return model.WaterV2Result{}, err
	}
	if prepared.HasIce {
		if err := settleGlacialStocks(cell, params, &result, column.iceSnow, column.iceMelt); err != nil {
			return model.WaterV2Result{}, err
		}
	}
	day.Flux.RunoffKg = max(0, day.State.LandLiquidKg-day.LandCapacityKg)
	day.State.LandLiquidKg -= day.Flux.RunoffKg
	return result, nil
}

// fundCondensation implements proportional sharing using integer cumulative
// prefixes. Each component's rounding error is less than one kilogram, and
// the paid components sum exactly to min(available vapor, total request).
func fundCondensation(req model.WaterV2Demand, paidEvap, vapor int64) (model.WaterV2Demand, error) {
	if req.RainKg < 0 || req.SnowKg < 0 || req.DewKg < 0 || req.EvapKg < 0 ||
		(req.EvapKg != 0 && req.DewKg != 0) || paidEvap < 0 || paidEvap > req.EvapKg || vapor < 0 {
		return model.WaterV2Demand{}, fmt.Errorf("water: invalid V2 requests or paid evaporation")
	}
	precip := req.RainKg
	if err := addMass(&precip, req.SnowKg); err != nil {
		return model.WaterV2Demand{}, err
	}
	total := precip
	if err := addMass(&total, req.DewKg); err != nil {
		return model.WaterV2Demand{}, err
	}
	available := min(total, vapor)
	rain := areaShare(available, req.RainKg, total)
	rainAndSnow := areaShare(available, precip, total)
	return model.WaterV2Demand{
		RainKg: rain, SnowKg: rainAndSnow - rain,
		DewKg: available - rainAndSnow, EvapKg: paidEvap,
	}, nil
}
