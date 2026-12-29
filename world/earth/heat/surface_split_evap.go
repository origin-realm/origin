package heat

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/heat/seaice"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water"
)

// SurfaceV2SplitEvap is the successor to SurfaceV2's covered column. It owns
// a new operator identity: each piece keeps its own evaporation request and
// payable heat. The earlier V2 method and archived worlds are unchanged.
func (v *V2Radiation) SurfaceV2SplitEvap(cell model.Cell, forcing model.Forcing, drivers model.V2Drivers, prior model.V2CellState) (model.HeatDay, model.WaterV2Prepared, error) {
	base, err := v.radiateV2(cell, forcing, drivers, prior, false)
	if err != nil {
		return model.HeatDay{}, model.WaterV2Prepared{}, err
	}
	open := cell.OceanAreaM2() - cell.NonLandIceM2
	if open == 0 {
		prepared, err := water.PrepareV2WithMarineEvap(cell, forcing, base.Temp, prior, base.Bounds, model.MarineEvapGrants{})
		return base, prepared, err
	}
	g, err := geometryFor(cell)
	if err != nil {
		return model.HeatDay{}, model.WaterV2Prepared{}, err
	}
	opening, err := marineForcingV2(g, open, forcing, drivers, prior, base)
	if err != nil {
		return model.HeatDay{}, model.WaterV2Prepared{}, err
	}
	var paid model.WaterV2Prepared
	for range v2LEPasses {
		radiation, phase, err := marineRadiationV2(g, base, opening, paid)
		if err != nil {
			return model.HeatDay{}, model.WaterV2Prepared{}, err
		}
		grants, err := marineEvapGrantsV2(g, opening, radiation.Bounds, paid)
		if err != nil {
			return model.HeatDay{}, model.WaterV2Prepared{}, err
		}
		prepared, err := water.PrepareV2WithMarineEvap(cell, forcing, radiation.Temp, prior, radiation.Bounds, grants)
		if err != nil {
			return model.HeatDay{}, model.WaterV2Prepared{}, err
		}
		if paidMarineVapor(prepared) != paidMarineVapor(paid) {
			paid = prepared
			continue
		}
		prepared, err = water.PrepareMarinePhaseV2(cell, prepared, phase)
		return radiation, prepared, err
	}
	return model.HeatDay{}, model.WaterV2Prepared{}, fmt.Errorf("heat V2 split evaporation did not stabilize")
}

func marineEvapGrantsV2(g geometry, opening marineOpening, bounds model.WaterHeatBounds, paid model.WaterV2Prepared) (model.MarineEvapGrants, error) {
	// The exact numerator retains even a fractional m² ice tile. It fixes
	// the original request split, not the ice mass or the flux duration.
	wetNumerator := v2FullIceKgM2 * opening.exposedM2
	iceNumerator := min(opening.iceKg, wetNumerator)
	openNumerator := wetNumerator - iceNumerator
	openHeat, err := aliquotEnergy(bounds.SeaCooling, openNumerator, v2FullIceKgM2*opening.oceanM2, g.area)
	if err != nil {
		return model.MarineEvapGrants{}, err
	}
	grants := model.MarineEvapGrants{IceAreaNumerator900: iceNumerator, OpenWaterCooling: openHeat}
	if iceNumerator == 0 {
		return grants, nil
	}
	iceArea := float64(iceNumerator) / v2FullIceKgM2
	ice := opening.iceForcing
	ice.IceThicknessM = float64(opening.iceKg) / (917 * iceArea)
	p := seaice.ReferenceParameters()
	window, err := seaice.EvaporationWindow(ice, p, secondsPerDay, iceArea)
	if err != nil {
		return model.MarineEvapGrants{}, err
	}
	// The physical window rounded down only at the payable whole kilograms.
	// Use that exact energy, rather than floating back to a whole-joule grant.
	grants.IceSkinCooling, err = model.EnergyProduct(window.MaximumSublimationKg, model.VaporizationJPerKg+model.FusionJPerKg, g.area)
	if err != nil {
		return model.MarineEvapGrants{}, err
	}
	// Frozen-geometry diagnostic for the evaporation-window estimate; the
	// actual piecewise Period can re-solve its skin if the ice later melts.
	ice.LatentUpWM2 = float64(paid.Day.Flux.SeaIceEvapKg) * float64(model.VaporizationJPerKg+model.FusionJPerKg) / (iceArea * secondsPerDay)
	skin, err := seaice.Ice(ice, p)
	if err != nil {
		return model.MarineEvapGrants{}, err
	}
	grants.IceSkinMK = int32(math.Round(1000 * skin.SkinK))
	return grants, nil
}

func aliquotEnergy(total model.Energy, numerator, denominator, area int64) (model.Energy, error) {
	if numerator == 0 {
		return model.Energy{}, nil
	}
	if numerator == denominator {
		return total, nil
	}
	value, err := model.WideJFromEnergy(total, area)
	if err != nil {
		return model.Energy{}, err
	}
	portion := value.BigInt()
	portion.Mul(portion, big.NewInt(numerator))
	portion.Quo(portion, big.NewInt(denominator))
	bounded, err := model.WideJFromBig(portion)
	if err != nil {
		return model.Energy{}, err
	}
	return model.EnergyFromWideJ(bounded, area)
}
