package water

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

// PrepareMarinePhaseV2 settles separately solved opening-water and zero-layer
// sea-ice phase windows before the mixed layer is transported. The thermal
// solver already booked the complete surface escrow in Sea: only the actual
// (freeze-melt)*Lf sensible counterpart is added here. Unused escrow is not
// credited again, and same-day new snowfall cannot sponsor older-ice melt.
func PrepareMarinePhaseV2(cell model.Cell, prepared model.WaterV2Prepared, grants model.MarinePhaseGrants) (model.WaterV2Prepared, error) {
	if err := validateCell(cell); err != nil {
		return model.WaterV2Prepared{}, err
	}
	if err := validateState(cell, prepared.Day.State); err != nil {
		return model.WaterV2Prepared{}, err
	}
	if prepared.MarineHandled {
		return model.WaterV2Prepared{}, fmt.Errorf("water: marine phase already handled")
	}
	for _, grant := range [...]model.Energy{grants.OpenFreeze, grants.OpenMelt, grants.SurfaceMelt} {
		if grant.Jm2 < 0 || validateIceEnergy(grant, cell.AreaM2) != nil {
			return model.WaterV2Prepared{}, fmt.Errorf("water: invalid nonnegative marine phase grant")
		}
	}
	if err := validateIceEnergy(grants.BasalFreeze, cell.AreaM2); err != nil {
		return model.WaterV2Prepared{}, err
	}
	prepared.MarineHandled = true
	open := openOceanArea(cell)
	if open == 0 {
		if grants != (model.MarinePhaseGrants{}) {
			return model.WaterV2Prepared{}, fmt.Errorf("water: marine phase grant without exposed sea")
		}
		return prepared, nil
	}
	if grants.OpenFreeze != (model.Energy{}) && grants.OpenMelt != (model.Energy{}) {
		return model.WaterV2Prepared{}, fmt.Errorf("water: conflicting open-water phase grants")
	}
	state, flux := &prepared.Day.State, &prepared.Day.Flux
	fromIce, fromLiquid := state.SeaIceKg, state.OceanLiquidKg
	area := cell.AreaM2
	top, err := model.MassFromEnergy(grants.SurfaceMelt, fusion, area)
	if err != nil {
		return model.WaterV2Prepared{}, err
	}
	marine := &prepared.MarinePhase
	marine.SurfaceMeltKg = min(top, fromIce)
	openMelt, err := model.MassFromEnergy(grants.OpenMelt, fusion, area)
	if err != nil {
		return model.WaterV2Prepared{}, err
	}
	basalGrant := grants.BasalFreeze
	basalMelt := basalGrant.Jm2 < 0
	if basalMelt {
		basalGrant = negate(basalGrant, area)
	}
	basal, err := model.MassFromEnergy(basalGrant, fusion, area)
	if err != nil {
		return model.WaterV2Prepared{}, err
	}
	if basalMelt {
		marine.BasalMeltKg = min(basal, fromIce-marine.SurfaceMeltKg)
	}
	marine.OpenMeltKg = min(openMelt, fromIce-marine.SurfaceMeltKg-marine.BasalMeltKg)
	flux.SeaMeltKg = marine.SurfaceMeltKg + marine.BasalMeltKg + marine.OpenMeltKg

	// Only the exposed share of the actual opening liquid can freeze. The
	// skin solver's heat resistance limits growth, not a fixed ice thickness.
	// The other share is beneath fixed cover and newly melted water is not an
	// opening source.
	freezeCapacity := areaShare(fromLiquid, open, cell.OceanAreaM2())
	openFreeze, err := model.MassFromEnergy(grants.OpenFreeze, fusion, area)
	if err != nil {
		return model.WaterV2Prepared{}, err
	}
	marine.OpenFreezeKg = min(openFreeze, freezeCapacity)
	if !basalMelt {
		marine.BasalFreezeKg = min(basal, freezeCapacity-marine.OpenFreezeKg)
	}
	flux.SeaFreezeKg = marine.OpenFreezeKg + marine.BasalFreezeKg

	state.SeaIceKg -= flux.SeaMeltKg
	state.OceanLiquidKg -= flux.SeaFreezeKg
	if err := addMass(&state.SeaIceKg, flux.SeaFreezeKg); err != nil {
		return model.WaterV2Prepared{}, err
	}
	if err := addMass(&state.OceanLiquidKg, flux.SeaMeltKg); err != nil {
		return model.WaterV2Prepared{}, err
	}
	if err := addHeat(&prepared.Day.Latent.Sea, flux.SeaFreezeKg-flux.SeaMeltKg, fusion, area); err != nil {
		return model.WaterV2Prepared{}, err
	}
	return prepared, nil
}
