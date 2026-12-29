package heat

import (
	"fmt"
	"math"
	"math/bits"

	"github.com/origin-realm/origin/world/earth/heat/seaice"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water"
)

const (
	v2FullIceKgM2  = 900                         // V1 optical-coverage scale; not a maximum ice thickness.
	v2IceWaterDrag = 0.0058 * 0.01 * 1025 * 3990 // CLIMBER-X C13, W/(m² K).
	v2LEPasses     = 6
)

// SurfaceV2 is the one-column joint radiation/evaporation/sea-ice phase cut
// for the V2 composer. Trial evaporation payments operate on the unchanged
// opening state. Only the settled pass is returned. Its sea condensable/vapor
// phase and escrow ledger must be settled before horizontal ocean transport.
func (v *V2Radiation) SurfaceV2(cell model.Cell, forcing model.Forcing, drivers model.V2Drivers, prior model.V2CellState) (model.HeatDay, model.WaterV2Prepared, error) {
	base, err := v.radiateV2(cell, forcing, drivers, prior, false)
	if err != nil {
		return model.HeatDay{}, model.WaterV2Prepared{}, err
	}
	open := cell.OceanAreaM2() - cell.NonLandIceM2
	if open == 0 {
		prepared, err := water.PrepareV2WithIce(cell, forcing, base.Temp, prior, base.Bounds)
		return base, prepared, err
	}
	fit, err := geometryFor(cell)
	if err != nil {
		return model.HeatDay{}, model.WaterV2Prepared{}, err
	}
	input, err := marineForcingV2(fit, open, forcing, drivers, prior, base)
	if err != nil {
		return model.HeatDay{}, model.WaterV2Prepared{}, err
	}
	var oldPayment model.WaterV2Prepared
	for range v2LEPasses {
		actual, grants, err := marineRadiationV2(fit, base, input, oldPayment)
		if err != nil {
			return model.HeatDay{}, model.WaterV2Prepared{}, err
		}
		prepared, err := water.PrepareV2WithIce(cell, forcing, actual.Temp, prior, actual.Bounds)
		if err != nil {
			return model.HeatDay{}, model.WaterV2Prepared{}, err
		}
		if paidMarineVapor(prepared) != paidMarineVapor(oldPayment) {
			oldPayment = prepared
			continue
		}
		prepared, err = water.PrepareMarinePhaseV2(cell, prepared, grants)
		if err != nil {
			return model.HeatDay{}, model.WaterV2Prepared{}, err
		}
		return actual, prepared, nil
	}
	return model.HeatDay{}, model.WaterV2Prepared{}, fmt.Errorf("heat v2: payable marine evaporation did not stabilize")
}

func paidMarineVapor(p model.WaterV2Prepared) [2]int64 {
	return [2]int64{p.Day.Flux.OceanLiquidEvapKg, p.Day.Flux.SeaIceEvapKg}
}

type marineOpening struct {
	oceanM2, exposedM2           int64
	iceKg, liquidKg              int64
	iceForcing, openWaterForcing seaice.Input
}

func marineForcingV2(g geometry, open int64, forcing model.Forcing, drivers model.V2Drivers, prior model.V2CellState, base model.HeatDay) (marineOpening, error) {
	t, err := g.temperatures(unpack(base.State))
	if err != nil {
		return marineOpening{}, err
	}
	waterStock := prior.Physical.Water
	if open < 1 || waterStock.OceanLiquidKg < 0 || waterStock.SeaIceKg < 0 {
		return marineOpening{}, fmt.Errorf("heat v2: invalid marine opening inventory or area")
	}
	airK := t[air] + g.airOffsetsK[sea]
	wind := float64(forcing.WindMmS) / 1000
	if drivers.Physical.Present&model.HasWindVector != 0 {
		wind = math.Hypot(float64(drivers.Physical.WindEastMmS), float64(drivers.Physical.WindNorthMmS)) / 1000
	}
	common := seaice.Input{
		AirK: airK, WaterK: t[sea], FreezingK: seawaterFreezingMK / 1000.0,
		AirDensityKgM3: g.pressurePa / (airGas * airK), WindMS: wind,
		ShortwaveDownWM2: float64(base.SurfaceSWMilliWPerM2) / 1000,
		LongwaveDownWM2:  v2DownwardLongwaveWPerM2(drivers.Physical, t[air], g.airOffsetsK[sea]),
		Albedo:           seaAlbedo,
	}
	opening := marineOpening{
		oceanM2: g.tileArea[sea], exposedM2: open, iceKg: waterStock.SeaIceKg, liquidKg: waterStock.OceanLiquidKg,
		iceForcing: common, openWaterForcing: common,
	}
	if opening.iceKg > 0 {
		// Same coverage scale as the zero-layer period solver. Once covered,
		// extra mass raises thickness without a hard maximum.
		iceFraction := min(1, float64(opening.iceKg)/(v2FullIceKgM2*float64(open)))
		opening.iceForcing.Albedo = seaIceAlbedo
		// Implicit mixed-layer response to its own interfacial flux prevents
		// this one exchange from overstepping the local freezing temperature.
		fraction := float64(open) / float64(g.area) * iceFraction
		factor := 1 + v2IceWaterDrag*fraction*secondsPerDay/g.capacity[sea]
		opening.iceForcing.OceanUpWM2 = v2IceWaterDrag * (t[sea] - common.FreezingK) / factor
	}
	return opening, nil
}

func marineRadiationV2(g geometry, base model.HeatDay, opening marineOpening, paid model.WaterV2Prepared) (model.HeatDay, model.MarinePhaseGrants, error) {
	if paid.Day.Flux.SeaIceEvapKg < 0 || paid.Day.Flux.SeaIceEvapKg > opening.iceKg ||
		paid.Day.Flux.OceanLiquidEvapKg < 0 || paid.Day.Flux.OceanLiquidEvapKg > opening.liquidKg {
		return model.HeatDay{}, model.MarinePhaseGrants{}, fmt.Errorf("heat v2: invalid paid marine evaporation")
	}
	openLatent := float64(paid.Day.Flux.OceanLiquidEvapKg) * float64(model.VaporizationJPerKg)
	iceLatent := float64(paid.Day.Flux.SeaIceEvapKg) * float64(model.VaporizationJPerKg+model.FusionJPerKg)
	// A fixed shelf's water must not finance exposed floating-ice growth.
	// Use the actual current liquid stock, not a fixed ice-thickness limit.
	high, low := bits.Mul64(uint64(opening.liquidKg-paid.Day.Flux.OceanLiquidEvapKg), uint64(opening.exposedM2))
	exposedLiquid, _ := bits.Div64(high, low, uint64(opening.oceanM2))
	boundary, err := seaice.Period(seaice.PeriodInput{
		Seconds: secondsPerDay, ExposedSeaAreaM2: opening.exposedM2,
		OpeningIceKg: opening.iceKg, AvailableIceKg: opening.iceKg - paid.Day.Flux.SeaIceEvapKg,
		AvailableLiquidKg: int64(exposedLiquid),
		Ice:               opening.iceForcing, OpenWater: opening.openWaterForcing,
		IceLatentJ: iceLatent, OpenLatentJ: openLatent,
	}, seaice.ReferenceParameters())
	if err != nil {
		return model.HeatDay{}, model.MarinePhaseGrants{}, err
	}
	exposed := float64(opening.exposedM2) / float64(g.area)
	ledger := dailyLedger{area: g.area, state: unpack(base.State), absorbed: base.AbsorbedSW, outgoing: base.OutgoingLW}
	ledger.credit(sea, amount(boundary.AbsorbedShortwaveJPerM2*exposed, g.area))
	ledger.escape(sea, (1-airEmissivity)*boundary.OutgoingLongwaveJPerM2*exposed)
	ledger.exchange(sea, air, (airEmissivity*boundary.OutgoingLongwaveJPerM2-boundary.AbsorbedLongwaveJPerM2+boundary.SensibleUpJPerM2)*exposed)
	if ledger.err != nil {
		return model.HeatDay{}, model.MarinePhaseGrants{}, ledger.err
	}
	grants := model.MarinePhaseGrants{
		BasalFreeze: amount(boundary.BasalFreezeJPerM2*exposed, g.area),
		SurfaceMelt: amount(boundary.SurfaceMeltJPerM2*exposed, g.area),
	}
	// The signed cover-phase energy still in the radiation-only sea state
	// must not fund separate evaporation or open-water freezing. Put the
	// bound on the mixed layer alone, excluding the not-yet-paid phase grant.
	escrow, err := model.AddEnergy(grants.SurfaceMelt, opposite(grants.BasalFreeze, g.area), g.area)
	if err != nil {
		return model.HeatDay{}, model.MarinePhaseGrants{}, err
	}
	physical := ledger.state
	physical[sea], err = model.AddEnergy(physical[sea], opposite(escrow, g.area), g.area)
	if err != nil {
		return model.HeatDay{}, model.MarinePhaseGrants{}, err
	}
	physicalT, err := g.temperatures(physical)
	if err != nil {
		return model.HeatDay{}, model.MarinePhaseGrants{}, err
	}
	bounds, err := g.waterBounds(physical)
	if err != nil {
		return model.HeatDay{}, model.MarinePhaseGrants{}, err
	}
	if boundary.OpenAreaSeconds > 0 {
		seaAfterE, err := model.AddEnergy(physical[sea], paid.Day.Latent.Sea, g.area)
		if err != nil {
			return model.HeatDay{}, model.MarinePhaseGrants{}, err
		}
		freezing := amountAtMK(g.tileArea[sea], seaCapacity, seawaterFreezingMK, g.area)
		grants.OpenFreeze, err = nonnegativeDifference(freezing, seaAfterE, g.area)
		if err != nil {
			return model.HeatDay{}, model.MarinePhaseGrants{}, err
		}
	}
	base.State, base.Temp, base.Bounds = pack(ledger.state), reported(physicalT), bounds
	base.AbsorbedSW, base.OutgoingLW = ledger.absorbed, ledger.outgoing
	return base, grants, nil
}
