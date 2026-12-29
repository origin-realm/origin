package water

import (
	"fmt"
	"math"
	"math/bits"

	"github.com/origin-realm/origin/world/earth/model"
)

func validateV2Ice(cell model.Cell, water model.WaterState, ice model.V2IceState) error {
	if ice.LandIceSnowKg < 0 || ice.LandIceSnowKg > water.SnowKg ||
		ice.LandOpeningSnowKg < 0 || ice.ShelfOpeningSnowKg < 0 ||
		ice.LandPersistentSnowKg < 0 || ice.LandPersistentSnowKg > min(ice.LandOpeningSnowKg, ice.LandIceSnowKg) ||
		ice.ShelfPersistentSnowKg < 0 || ice.ShelfPersistentSnowKg > min(ice.ShelfOpeningSnowKg, water.NonLandSnowKg) {
		return fmt.Errorf("water: invalid V2 ice snow identity or annual survivors")
	}
	bare := cell.BareLandAreaM2()
	landIce := cell.LandAreaM2() - bare
	if (bare == 0 && water.SnowKg != ice.LandIceSnowKg) ||
		(landIce == 0 && (ice.LandIceSnowKg != 0 || ice.LandSMB.MassKg != 0)) ||
		(fixedCoverArea(cell) == 0 && ice.ShelfSMB.MassKg != 0) ||
		(openOceanArea(cell) == 0 && ice.Iceberg.MassKg != 0) {
		return fmt.Errorf("water: V2 solid stock occupies an absent support")
	}
	for _, stock := range [...]IceStock{
		{MassKg: water.SnowKg - ice.LandIceSnowKg, Sensible: ice.BareSnowSensible},
		{MassKg: ice.LandIceSnowKg, Sensible: ice.LandIceSnowSensible},
		{MassKg: water.NonLandSnowKg, Sensible: ice.NonLandSnowSensible},
		IceStock(ice.LandSMB), IceStock(ice.ShelfSMB), IceStock(ice.Iceberg),
	} {
		if err := validateIceStock(stock, cell.AreaM2); err != nil {
			return err
		}
	}
	return nil
}

func (c *columnSurfaces) bindSnowHeat(ice *model.V2IceState, flux *model.V2IceFlux) {
	c.land.cold = &ice.BareSnowSensible
	c.ice.cold = &ice.LandIceSnowSensible
	c.fixed.cold = &ice.NonLandSnowSensible
	c.land.iceFlux, c.ice.iceFlux, c.fixed.iceFlux = &flux.Bare, &flux.Land, &flux.Shelf
}

func (c *columnSurfaces) conditionActiveSnow(cell model.Cell, temp model.Temperatures) error {
	bare := cell.BareLandAreaM2()
	if err := c.land.condition(temp.LandMK, bare, soilHeatCapacityM2, cell.AreaM2); err != nil {
		return err
	}
	if err := c.ice.condition(temp.IceMK, cell.LandAreaM2()-bare, fixedIceHeatCapacityM2, cell.AreaM2); err != nil {
		return err
	}
	return c.fixed.condition(temp.IceMK, fixedCoverArea(cell), fixedIceHeatCapacityM2, cell.AreaM2)
}

func (s *surface) condition(tempMK int32, support, capacityM2, area int64) error {
	if *s.solid == 0 {
		return nil
	}
	if support <= 0 {
		return fmt.Errorf("water: snow lacks active heat surface")
	}
	available, err := model.AddEnergy(s.cooling, s.heat, area)
	if err != nil {
		return err
	}
	if available.Jm2 < 0 {
		available = model.Energy{}
	}
	// Debits already incurred by evaporation and credits from condensation
	// change this surface's effective temperature before snow exchanges heat.
	sensibleJ := math.FMA(float64(s.heat.Jm2), float64(area), float64(s.heat.RemJ))
	surfaceAnomalyMK := 1000 * sensibleJ / (float64(support) * float64(capacityM2))
	stock := IceStock{MassKg: *s.solid, Sensible: *s.cold}
	conditioned, surfaceCredit, err := conditionSnow(stock, tempMK+int32(math.Round(surfaceAnomalyMK)), support, capacityM2, area, available)
	if err != nil {
		return err
	}
	*s.cold = conditioned.Sensible
	s.iceFlux.Conduction = negate(surfaceCredit, area)
	s.heat, err = model.AddEnergy(s.heat, surfaceCredit, area)
	return err
}

// settleGlacialStocks first releases already classified SMB inventory through
// proved routes, then classifies the surviving positive annual accumulation.
// A parcel entering the SMB pool today cannot be discharged by today's release.
func settleGlacialStocks(cell model.Cell, params model.V2WaterParams, result *model.WaterV2Result, landIceSnow, landIceMelt int64) error {
	area, ice, day := cell.AreaM2, &result.Ice, &result.Day
	var err error
	ice.LandPersistentSnowKg = max(0, ice.LandPersistentSnowKg-landIceMelt)
	ice.ShelfPersistentSnowKg = max(0, ice.ShelfPersistentSnowKg-day.Flux.NonLandMeltKg)
	ice.LandIceSnowKg = landIceSnow
	if err := exportSMB(&ice.LandSMB, &ice.LandSMBRem, params.LandCalvingConnected, area, &result.LandCalvingKg, &result.LandCalvingHeatJ); err != nil {
		return err
	}
	if err := exportSMB(&ice.ShelfSMB, &ice.ShelfSMBRem, params.ShelfCalvingConnected, area, &result.FixedNonLandCalvingKg, &result.FixedNonLandCalvingHeatJ); err != nil {
		return err
	}
	if params.DayOfYear == 365 {
		result.IceFlux.LandSMBIn, err = classifyAnnualIce(&ice.LandIceSnowKg, &ice.LandIceSnowSensible, &ice.LandOpeningSnowKg, &ice.LandPersistentSnowKg, &ice.LandSMB, area)
		if err != nil {
			return err
		}
		day.State.SnowKg -= result.IceFlux.LandSMBIn.MassKg
		result.IceFlux.ShelfSMBIn, err = classifyAnnualIce(&day.State.NonLandSnowKg, &ice.NonLandSnowSensible, &ice.ShelfOpeningSnowKg, &ice.ShelfPersistentSnowKg, &ice.ShelfSMB, area)
		if err != nil {
			return err
		}
	}
	if !params.LandCalvingConnected {
		result.IceFlux.LandStrandedKg = ice.LandSMB.MassKg
	}
	if !params.ShelfCalvingConnected {
		result.IceFlux.ShelfStrandedKg = ice.ShelfSMB.MassKg
	}
	if err := settleIceberg(params.IcebergMelt, result, area); err != nil {
		return err
	}
	return validateV2Ice(cell, day.State, *ice)
}

func exportSMB(stock *model.V2IceReservoir, remainder *int64, connected bool, area int64, mass *int64, cold *model.WideJ) error {
	remaining, parcel, next, err := RelaxIceStock(IceStock(*stock), *remainder, connected, area)
	if err != nil {
		return err
	}
	*stock, *remainder = model.V2IceReservoir(remaining), next
	*mass, *cold = parcel.MassKg, wholeIceEnergy(parcel.Sensible, area)
	return nil
}

// classifyAnnualIce transfers no more than both the actual positive increase
// across this year and the lower bound of its old survivors. Fresh snowfall
// therefore cannot be cleared from the surface at the first year boundary.
func classifyAnnualIce(snow *int64, sensible *model.Energy, opening, persistent *int64, backlog *model.V2IceReservoir, area int64) (model.V2IceReservoir, error) {
	eligible := min(*persistent, max(0, *snow-*opening))
	unclassified, parcel, err := SplitIceStock(IceStock{MassKg: *snow, Sensible: *sensible}, eligible, area)
	if err != nil {
		return model.V2IceReservoir{}, err
	}
	if err := addMass(&backlog.MassKg, parcel.MassKg); err != nil {
		return model.V2IceReservoir{}, err
	}
	backlog.Sensible, err = model.AddEnergy(backlog.Sensible, parcel.Sensible, area)
	if err != nil {
		return model.V2IceReservoir{}, err
	}
	*snow, *sensible = unclassified.MassKg, unclassified.Sensible
	*opening, *persistent = *snow, *snow
	return model.V2IceReservoir(parcel), nil
}

func settleIceberg(grant model.Energy, result *model.WaterV2Result, area int64) error {
	if err := validateIceEnergy(grant, area); err != nil || grant.Jm2 < 0 {
		return fmt.Errorf("water: invalid iceberg melt heat window")
	}
	if result.Ice.Iceberg.MassKg == 0 || grant == (model.Energy{}) {
		return nil
	}
	day := &result.Day
	available, err := model.AddEnergy(grant, day.Latent.Sea, area)
	if err != nil {
		return err
	}
	if available.Jm2 < 0 {
		return nil
	}
	left, melted, spent, err := WarmPhaseIceStock(IceStock(result.Ice.Iceberg), available, fusion, area)
	if err != nil {
		return err
	}
	// Sub-kilogram melt budget can still warm the remaining ice. Record
	// the actual stock warming, rather than silently assigning a new ice
	// temperature or taking heat without an equal iceberg credit.
	unspent, err := model.AddEnergy(available, negate(spent, area), area)
	if err != nil {
		return err
	}
	warming := minThermalEnergy(unspent, negate(left.Sensible, area))
	left.Sensible, err = model.AddEnergy(left.Sensible, warming, area)
	if err != nil {
		return err
	}
	spent, err = model.AddEnergy(spent, warming, area)
	if err != nil {
		return err
	}
	result.Ice.Iceberg = model.V2IceReservoir(left)
	result.IceFlux.IcebergMelt = model.V2IceReservoir(melted)
	result.IceFlux.IcebergWarming = warming
	if err := addMass(&day.State.OceanLiquidKg, melted.MassKg); err != nil {
		return err
	}
	day.Latent.Sea, err = model.AddEnergy(day.Latent.Sea, negate(spent, area), area)
	return err
}

func wholeIceEnergy(e model.Energy, area int64) model.WideJ {
	hi, lo := bits.Mul64(uint64(e.Jm2), uint64(area))
	if e.Jm2 < 0 {
		hi -= uint64(area) // signed density times a positive area
	}
	lo, carry := bits.Add64(lo, uint64(e.RemJ), 0)
	return model.WideJ{High: int64(hi + carry), Low: lo}
}
