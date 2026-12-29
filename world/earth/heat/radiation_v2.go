package heat

import (
	"fmt"
	"math/bits"

	"github.com/origin-realm/origin/world/earth/heat/profile"
	"github.com/origin-realm/origin/world/earth/model"
)

// V2Radiation binds one immutable orbital calendar to the V2 recipe. It is
// separate from Step and its V1 calendar caches and has no gas heat increment.
type V2Radiation struct {
	config   profile.Config
	rows     int
	calendar *profile.Calendar
}

func NewV2Radiation(config profile.Config, rows int) (*V2Radiation, error) {
	return newV2Radiation(config, rows, profile.NewCalendar)
}

// NewV2RadiationWithLatitudeBands keeps the radiation closure but uses the
// latitude-integrated TOA calendar for the new stable Earth recipe.
func NewV2RadiationWithLatitudeBands(config profile.Config, rows int) (*V2Radiation, error) {
	return newV2Radiation(config, rows, profile.NewLatitudeCalendar)
}

func newV2Radiation(config profile.Config, rows int, buildCalendar func(profile.Config, int) (*profile.Calendar, error)) (*V2Radiation, error) {
	calendar, err := buildCalendar(config, rows)
	if err != nil {
		return nil, err
	}
	applied, err := config.AppliedGasWPerM2()
	if err != nil || applied != 0 {
		return nil, fmt.Errorf("V2 prescribed radiation requires diagnostic-only trace-gas forcing")
	}
	return &V2Radiation{config: config, rows: rows, calendar: calendar}, nil
}

// Config returns a value copy for inclusion in the caller's world identity.
func (r *V2Radiation) Config() profile.Config { return r.config }

// RadiateV2 advances daily SW, legacy grey LW and sensible exchange. A present
// rlds replaces only downward LW as an internally paid flux; TOA emission keeps
// its explicitly approximate V1 formula. Neither rlds nor gas diagnostics are
// booked as a new incoming boundary source. Sea-ice/actual-LE settlement is a
// separate caller responsibility and must not be counted again here.
func (r *V2Radiation) RadiateV2(cell model.Cell, forcing model.Forcing, drivers model.V2Drivers, prior model.V2CellState) (model.HeatDay, error) {
	if prior.Physical.Water.SeaIceKg > 0 {
		return model.HeatDay{}, fmt.Errorf("dynamic sea ice requires the coupled V2 sea-surface boundary")
	}
	return r.radiateV2(cell, forcing, drivers, prior, true)
}

// radiateV2 can omit the entire exposed-sea boundary so a companion sea-ice
// surface hook can replace it exactly once. The atmosphere's own SW and TOA LW
// remain here; omitted sea SW/LW/sensible terms must all be supplied by that hook.
func (r *V2Radiation) radiateV2(cell model.Cell, forcing model.Forcing, drivers model.V2Drivers, prior model.V2CellState, includeSea bool) (model.HeatDay, error) {
	if r == nil || r.calendar == nil || cell.GridRows != r.rows || cell.Row < 0 || cell.Row >= r.rows ||
		drivers.DayOfYear < 1 || drivers.DayOfYear > daysPerYear ||
		forcing.RSDSMwM2 < 0 || forcing.RSDSMwM2 > maxSupportedRadiation ||
		forcing.WindMmS < 0 || forcing.WindMmS > 100_000 {
		return model.HeatDay{}, fmt.Errorf("invalid V2 radiation time, grid or forcing")
	}
	if drivers.Physical.Present&model.HasDownwellingLongwave != 0 &&
		(drivers.Physical.DownwellingLongwaveMwM2 < 0 || drivers.Physical.DownwellingLongwaveMwM2 > maxSupportedRadiation) {
		return model.HeatDay{}, fmt.Errorf("invalid supplied downward longwave flux")
	}
	g, err := geometryFor(cell)
	if err != nil {
		return model.HeatDay{}, err
	}
	cover, err := v2HeatCover(cell, prior)
	if err != nil {
		return model.HeatDay{}, err
	}
	sun, err := r.calendar.Lookup(cell.Row, drivers.DayOfYear-1, forcing.RSDSMwM2)
	if err != nil {
		return model.HeatDay{}, err
	}
	geometryRadiation := radiation{toaMW: sun.TOAMWPerM2, surfaceMW: sun.SurfaceMWPerM2, unrealizedMW: sun.UnrealizedMWPerM2}
	sw := absorbedShortwave(g, geometryRadiation, cover)
	if !includeSea {
		sw[sea] = 0
	}
	var absorbed [reservoirCount]model.Energy
	for i, watts := range sw {
		absorbed[i] = amount(watts*secondsPerPhysicsStep, g.area)
	}
	ledger := dailyLedger{area: g.area, state: unpack(prior.Physical.Heat)}
	wind := float64(forcing.WindMmS) / 1000
	for range physicsSubsteps {
		t, err := g.temperatures(ledger.state)
		if err != nil {
			return model.HeatDay{}, err
		}
		radiateV2Surface(&ledger, g, t, drivers.Physical, absorbed, includeSea)
		if ledger.err != nil {
			return model.HeatDay{}, ledger.err
		}
		t, err = g.temperatures(ledger.state)
		if err != nil {
			return model.HeatDay{}, err
		}
		sensibleV2(&ledger, g, t, wind, includeSea)
		if ledger.err != nil {
			return model.HeatDay{}, ledger.err
		}
	}
	state := pack(ledger.state)
	temperature, bounds, err := DiagnoseV2(cell, state)
	if err != nil {
		return model.HeatDay{}, err
	}
	return model.HeatDay{
		State: state, Temp: temperature, Bounds: bounds,
		AbsorbedSW: ledger.absorbed, OutgoingLW: ledger.outgoing,
		SurfaceSWMilliWPerM2: sun.SurfaceMWPerM2, TOASWMilliWPerM2: sun.TOAMWPerM2,
		UnrealizedRSDSSWMilliWPerM2: sun.UnrealizedMWPerM2,
	}, nil
}

// v2DownwardLongwaveWPerM2 is the one downward boundary for all surface hooks.
// An explicitly supplied zero is data. With no rlds, the existing grey closure
// is retained; there is no Prata extrapolation or gas increment hidden here.
func v2DownwardLongwaveWPerM2(physical model.PhysicalInputs, airK, offsetK float64) float64 {
	if physical.Present&model.HasDownwellingLongwave != 0 {
		return float64(physical.DownwellingLongwaveMwM2) / 1000
	}
	return airEmissivity * blackbody(airK+offsetK)
}

func radiateV2Surface(ledger *dailyLedger, g geometry, t [reservoirCount]float64, physical model.PhysicalInputs, absorbed [reservoirCount]model.Energy, includeSea bool) {
	for i, gain := range absorbed {
		ledger.credit(i, gain)
	}
	ledger.escape(air, airEmissivity*blackbody(t[air]-emissionHeightM*lapseKPerM)*secondsPerPhysicsStep)
	for i := land; i < reservoirCount; i++ {
		if g.fraction[i] == 0 || i == sea && !includeSea {
			continue
		}
		emittingArea := g.fraction[i] * surfaceEmissivity
		up := emittingArea * blackbody(t[i])
		// Preserve the legacy operation ordering when rlds is absent: even
		// algebraically equivalent float products can alter low-order joules.
		netToAir := airEmissivity * (up - emittingArea*blackbody(t[air]+g.airOffsetsK[i]))
		if physical.Present&model.HasDownwellingLongwave != 0 {
			down := emittingArea * v2DownwardLongwaveWPerM2(physical, t[air], g.airOffsetsK[i])
			netToAir = airEmissivity*up - down
		}
		ledger.escape(i, (1-airEmissivity)*up*secondsPerPhysicsStep)
		ledger.exchange(i, air, netToAir*secondsPerPhysicsStep)
	}
}

func sensibleV2(ledger *dailyLedger, g geometry, t [reservoirCount]float64, wind float64, includeSea bool) {
	if !includeSea {
		g.fraction[sea] = 0
	}
	applySensible(ledger, g, t, wind)
}

// DiagnoseV2 recomputes pure sensible temperatures and usable phase windows.
// It does not alter state, apply latent heat, or fabricate a radiation budget.
func DiagnoseV2(cell model.Cell, state model.HeatState) (model.Temperatures, model.WaterHeatBounds, error) {
	g, err := geometryFor(cell)
	if err != nil {
		return model.Temperatures{}, model.WaterHeatBounds{}, err
	}
	t, err := g.temperatures(unpack(state))
	if err != nil {
		return model.Temperatures{}, model.WaterHeatBounds{}, err
	}
	bounds, err := g.waterBounds(unpack(state))
	if err != nil {
		return model.Temperatures{}, model.WaterHeatBounds{}, err
	}
	return reported(t), bounds, nil
}

// IcebergMeltV2 is only an upper energy allowance, not a transfer. Fresh iceberg
// melt requires mixed-layer heat above 0°C, not merely above saltwater freezing.
// Its caller must subtract other uses of the same sea heat before spending it.
func IcebergMeltV2(cell model.Cell, state model.V2CellState) (model.Energy, error) {
	if state.Ice.Iceberg.MassKg < 0 {
		return model.Energy{}, fmt.Errorf("negative iceberg mass")
	}
	g, err := geometryFor(cell)
	if err != nil {
		return model.Energy{}, err
	}
	if g.tileArea[sea] == 0 || state.Ice.Iceberg.MassKg == 0 {
		return model.Energy{}, nil
	}
	if _, err := g.temperatures(unpack(state.Physical.Heat)); err != nil {
		return model.Energy{}, err
	}
	threshold := amountAtMK(g.tileArea[sea], seaCapacity, freshwaterFreezingMK, g.area)
	return nonnegativeDifference(state.Physical.Heat.Sea, threshold, g.area)
}

func v2HeatCover(cell model.Cell, state model.V2CellState) (model.HeatCover, error) {
	w := state.Physical.Water
	if w.SnowKg < 0 || w.NonLandSnowKg < 0 || w.SeaIceKg < 0 || state.Ice.LandIceSnowKg < 0 || state.Ice.LandIceSnowKg > w.SnowKg {
		return model.HeatCover{}, fmt.Errorf("invalid V2 snow/ice coverage state")
	}
	landIceArea := cell.LandAreaM2() - cell.BareLandAreaM2()
	fixedCoverArea := int64(0)
	if cell.JointKnown {
		fixedCoverArea = cell.NonLandIceM2
	}
	openSeaArea := cell.OceanAreaM2() - fixedCoverArea
	if cell.BareLandAreaM2() == 0 && w.SnowKg-state.Ice.LandIceSnowKg != 0 ||
		landIceArea == 0 && state.Ice.LandIceSnowKg != 0 ||
		fixedCoverArea == 0 && w.NonLandSnowKg != 0 || openSeaArea == 0 && w.SeaIceKg != 0 {
		return model.HeatCover{}, fmt.Errorf("V2 snow/ice occupies an absent exposed surface")
	}
	return model.HeatCover{
		LandSnowPPM:    v2CoverPPM(w.SnowKg-state.Ice.LandIceSnowKg, cell.BareLandAreaM2()*100),
		IceSnowPPM:     v2CoverPPM(state.Ice.LandIceSnowKg, landIceArea*100),
		NonLandSnowPPM: v2CoverPPM(w.NonLandSnowKg, fixedCoverArea*100),
		SeaIcePPM:      v2CoverPPM(w.SeaIceKg, openSeaArea*900),
	}, nil
}

func v2CoverPPM(mass, full int64) int32 {
	if mass <= 0 || full <= 0 {
		return 0
	}
	if mass >= full {
		return perMillion
	}
	high, low := bits.Mul64(uint64(mass), perMillion)
	value, _ := bits.Div64(high, low, uint64(full))
	return int32(value)
}
