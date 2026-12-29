package water

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

const iceOpticalCoverageKgM2 = 900 // effective fractional footprint, not an ice mass or thickness cap

// PrepareV2WithMarineEvap is the distinct, face-split V2 recipe. It takes the
// same opening stocks as the atmospheric source stage and explicit heat grants
// from the coupled open-water and ice-skin solver. It never borrows upcoming
// precipitation, meltwater or an unused quota from the other exposed face.
func PrepareV2WithMarineEvap(cell model.Cell, forcing model.Forcing, temp model.Temperatures, prior model.V2CellState,
	bounds model.WaterHeatBounds, grants model.MarineEvapGrants) (model.WaterV2Prepared, error) {
	return prepareV2(cell, forcing, temp, prior.Physical.Water, &prior.Ice, bounds, &grants)
}

func marineEvapRequest(cell model.Cell, opening model.WaterState, requested int64, grants model.MarineEvapGrants) (model.V2MarineEvap, error) {
	open900 := openOceanArea(cell) * iceOpticalCoverageKgM2
	if grants.IceAreaNumerator900 != min(opening.SeaIceKg, open900) ||
		(grants.IceAreaNumerator900 > 0 && grants.IceSkinMK <= 0) {
		return model.V2MarineEvap{}, fmt.Errorf("water: marine evaporation coverage or ice skin does not match the opening state")
	}
	for _, grant := range [...]model.Energy{grants.IceSkinCooling, grants.OpenWaterCooling} {
		if grant.Jm2 < 0 || validateIceEnergy(grant, cell.AreaM2) != nil {
			return model.V2MarineEvap{}, fmt.Errorf("water: invalid marine evaporation sensible heat grant")
		}
	}
	_, _, sea := exposedShares(cell, max(requested, -requested))
	ice := areaShare(sea, grants.IceAreaNumerator900, open900)
	flux := model.V2MarineEvap{IceAreaNumerator900: grants.IceAreaNumerator900}
	if requested >= 0 {
		flux.OpenRequestedKg, flux.IceRequestedKg = sea-ice, ice
	} else {
		flux.OpenDewRequestedKg, flux.IceDewRequestedKg = sea-ice, ice
	}
	return flux, nil
}

func (c *columnSurfaces) exchangeMarine(cell model.Cell, temp model.Temperatures, request int64) (liquid, solid int64, err error) {
	if request == 0 {
		return 0, 0, nil
	}
	flux, grants := c.marineEvap, c.marineEvapGrants
	if request > 0 {
		liquid, solid, err = c.payMarineEvaporation(cell, flux, grants, request)
	} else {
		liquid, solid, err = c.depositMarineDew(cell, temp, flux, grants, -request)
	}
	if err != nil {
		return 0, 0, err
	}
	return liquid, solid, addLatent(&c.sea.heat, -liquid, -solid, cell.AreaM2)
}

func (c *columnSurfaces) payMarineEvaporation(cell model.Cell, flux *model.V2MarineEvap,
	grants model.MarineEvapGrants, request int64) (liquid, solid int64, err error) {
	if request != flux.OpenRequestedKg+flux.IceRequestedKg {
		return 0, 0, fmt.Errorf("water: marine evaporation does not match its signed forcing")
	}
	const cover = iceOpticalCoverageKgM2
	liquidOpenArea900 := openOceanArea(cell)*cover - grants.IceAreaNumerator900
	openStock := areaShare(*c.sea.liquid, liquidOpenArea900, cell.OceanAreaM2()*cover)
	openHeat, err := model.MassFromEnergy(grants.OpenWaterCooling, vaporization, cell.AreaM2)
	if err != nil {
		return 0, 0, err
	}
	iceHeat, err := model.MassFromEnergy(grants.IceSkinCooling, sublimation, cell.AreaM2)
	if err != nil {
		return 0, 0, err
	}
	liquid, flux.OpenUnmetWaterKg, flux.OpenUnmetHeatKg = payFace(flux.OpenRequestedKg, openStock, openHeat)
	solid, flux.IceUnmetWaterKg, flux.IceUnmetHeatKg = payFace(flux.IceRequestedKg, *c.sea.solid, iceHeat)
	flux.OpenPaidKg, flux.IcePaidKg = liquid, solid
	*c.sea.liquid -= liquid
	*c.sea.solid -= solid
	return liquid, solid, nil
}

func payFace(request, stock, thermal int64) (paid, unmetWater, unmetHeat int64) {
	stockBound := min(request, stock)
	paid = min(stockBound, thermal)
	return paid, request - stockBound, stockBound - paid
}

func (c *columnSurfaces) depositMarineDew(cell model.Cell, temp model.Temperatures, flux *model.V2MarineEvap,
	grants model.MarineEvapGrants, amount int64) (liquid, solid int64, err error) {
	flux.IceDewPaidKg = areaShare(amount, grants.IceAreaNumerator900, openOceanArea(cell)*iceOpticalCoverageKgM2)
	flux.OpenDewPaidKg = amount - flux.IceDewPaidKg
	if flux.IceDewPaidKg > flux.IceDewRequestedKg || flux.OpenDewPaidKg > flux.OpenDewRequestedKg {
		return 0, 0, fmt.Errorf("water: marine condensation exceeds its face request")
	}
	if grants.IceSkinMK < freshwaterFreezeMK {
		flux.IceFrostKg = flux.IceDewPaidKg
	}
	if temp.SeaMK < seawaterFreezeMK {
		flux.OpenFrostKg = flux.OpenDewPaidKg
	}
	frost := flux.IceFrostKg + flux.OpenFrostKg
	dew := amount - frost
	if err := addMass(c.sea.solid, frost); err != nil {
		return 0, 0, err
	}
	if err := addMass(c.sea.liquid, dew); err != nil {
		return 0, 0, err
	}
	return -dew, -frost, nil
}
