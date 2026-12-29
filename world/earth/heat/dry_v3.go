package heat

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

// V3RadiationTerms are committed fluxes, not inferred inventory differences.
// Longwave terms are positive upward through the top of the atmosphere.
type V3RadiationTerms struct {
	AirSW, SolidSW, WetSW model.Energy
	AirLW, SolidLW, WetLW model.Energy
}

func (r V3RadiationTerms) Totals(areaM2 int64) (absorbed, outgoing model.Energy, err error) {
	ledger := dailyLedger{area: areaM2}
	for _, term := range []model.Energy{r.AirSW, r.SolidSW, r.WetSW} {
		ledger.add(&absorbed, term)
	}
	for _, term := range []model.Energy{r.AirLW, r.SolidLW, r.WetLW} {
		ledger.add(&outgoing, term)
	}
	return absorbed, outgoing, ledger.err
}

// DryOpeningV3 carries only atmospheric, bare land and permanent ice sensible
// stores. Sea must be absent. V3-A retains the terrain pressure/capacity prior
// and must not change the dry opening state or feed observed pressure back.
type DryOpeningV3 struct {
	Heat          model.HeatState
	Water         model.WaterState
	Ice           model.V2IceState
	ObserveFluxes bool // Request diagnostics only; never changes a flux or stock.
}

// DryExchangeTermsV3 records the already rounded internal exchanges with Air,
// positive into Air. TOA SW/LW remain separately in DrySurfaceV3.Bands.
type DryExchangeTermsV3 struct {
	Captured                                  bool
	LWLandIntoAir, LWFixedIntoAir             model.Energy
	SensibleLandIntoAir, SensibleFixedIntoAir model.Energy
}

type DrySurfaceV3 struct {
	Heat            model.HeatState
	Temp            model.Temperatures
	Bounds          model.WaterHeatBounds
	Bands           V3RadiationTerms
	Exchange        DryExchangeTermsV3
	SurfaceSWMilliW int32
	TOASWMilliW     int32
	UnrealizedSW    int32
	SeaLevelAirK    float64
	SeaLevelAirPa   float64 // Terrain-pressure prior used for marine air density; not source SLP.
	SurfaceWindMS   float64
	MarineDownLWWM2 float64
}

// BeginSurfaceV3 advances the atmosphere and exposed solid facets only. The
// existing orbital and grey-atmosphere closures remain independent of the
// new marine mass law. Fixed shelves use the existing combined permanent-ice
// active layer, never the liquid temperature underneath.
func (r *V2Radiation) BeginSurfaceV3(cell model.Cell, f model.Forcing, d model.V2Drivers, start DryOpeningV3) (DrySurfaceV3, error) {
	if r == nil || r.calendar == nil || cell.GridRows != r.rows || d.DayOfYear < 1 || d.DayOfYear > daysPerYear ||
		f.WindMmS < 0 || f.WindMmS > 100_000 {
		return DrySurfaceV3{}, fmt.Errorf("heat V3: invalid orbital day, grid or atmospheric forcing")
	}
	if d.Physical.Present != 0 {
		return DrySurfaceV3{}, fmt.Errorf("heat V3-A: additional physical forcing requires a distinct recipe")
	}
	g, err := dryGeometryV3(cell)
	if err != nil {
		return DrySurfaceV3{}, err
	}
	sun, err := r.calendar.Lookup(cell.Row, d.DayOfYear-1, f.RSDSMwM2)
	if err != nil {
		return DrySurfaceV3{}, err
	}
	// Legacy coverage validates all land and shelf snow geometry. V3 water
	// is carried on wet nodes, not by these legacy coarse Sea fields.
	if start.Water.OceanLiquidKg != 0 || start.Water.SeaIceKg != 0 || start.Ice.Iceberg.MassKg != 0 || start.Ice.Iceberg.Sensible != (model.Energy{}) {
		return DrySurfaceV3{}, fmt.Errorf("heat V3: marine matter must be supplied on wet supports")
	}
	cover, err := v2HeatCover(cell, model.V2CellState{Physical: model.CellState{Water: start.Water}, Ice: start.Ice})
	if err != nil {
		return DrySurfaceV3{}, err
	}
	sw := absorbedShortwave(g, radiation{toaMW: sun.TOAMWPerM2, surfaceMW: sun.SurfaceMWPerM2}, cover)
	wind := float64(f.WindMmS) / 1000
	l := dailyLedger{area: g.area, state: unpack(start.Heat)}
	var observed DryExchangeTermsV3
	if start.ObserveFluxes {
		observed.Captured, l.observed = true, &observed
	}
	var terms V3RadiationTerms
	for range physicsSubsteps {
		t, err := g.temperatures(l.state)
		if err != nil {
			return DrySurfaceV3{}, err
		}
		airSW := amount(sw[air]*secondsPerPhysicsStep, g.area)
		l.credit(air, airSW)
		l.add(&terms.AirSW, airSW)
		airLW := airEmissivity * blackbody(t[air]-emissionHeightM*lapseKPerM) * secondsPerPhysicsStep
		l.escape(air, airLW)
		l.add(&terms.AirLW, amount(airLW, g.area))
		for _, i := range [...]int{land, ice} {
			if g.fraction[i] == 0 {
				continue
			}
			gain := amount(sw[i]*secondsPerPhysicsStep, g.area)
			l.credit(i, gain)
			l.add(&terms.SolidSW, gain)
			area := g.fraction[i] * surfaceEmissivity
			up := area * blackbody(t[i])
			escape := (1 - airEmissivity) * up * secondsPerPhysicsStep
			l.escape(i, escape)
			l.add(&terms.SolidLW, amount(escape, g.area))
			netToAir := airEmissivity * (up - area*blackbody(t[air]+g.airOffsetsK[i]))
			l.exchange(i, air, netToAir*secondsPerPhysicsStep)
		}
		if l.err != nil {
			return DrySurfaceV3{}, l.err
		}
		t, err = g.temperatures(l.state)
		if err != nil {
			return DrySurfaceV3{}, err
		}
		l.observingSensible = true
		applySensible(&l, g, t, wind)
		l.observingSensible = false
		if l.err != nil {
			return DrySurfaceV3{}, l.err
		}
	}
	t, err := g.temperatures(l.state)
	if err != nil {
		return DrySurfaceV3{}, err
	}
	bounds, err := g.waterBounds(l.state)
	if err != nil {
		return DrySurfaceV3{}, err
	}
	return DrySurfaceV3{
		Heat: pack(l.state), Temp: reported(t), Bounds: bounds, Bands: terms, Exchange: observed,
		SurfaceSWMilliW: sun.SurfaceMWPerM2, TOASWMilliW: sun.TOAMWPerM2, UnrealizedSW: sun.UnrealizedMWPerM2,
		SeaLevelAirK: t[air] + g.airOffsetsK[sea], SeaLevelAirPa: g.pressurePa,
		SurfaceWindMS: wind, MarineDownLWWM2: v2DownwardLongwaveWPerM2(model.PhysicalInputs{}, t[air], g.airOffsetsK[sea]),
	}, nil
}

// DiagnoseDryV3 refreshes the dry phase bounds after exact internal transfers,
// including atmospheric transport. V3-A uses the same terrain pressure prior.
func DiagnoseDryV3(cell model.Cell, state model.HeatState) (model.Temperatures, model.WaterHeatBounds, error) {
	g, err := dryGeometryV3(cell)
	if err != nil {
		return model.Temperatures{}, model.WaterHeatBounds{}, err
	}
	t, err := g.temperatures(unpack(state))
	if err != nil {
		return model.Temperatures{}, model.WaterHeatBounds{}, err
	}
	bounds, err := g.waterBounds(unpack(state))
	return reported(t), bounds, err
}

func dryGeometryV3(cell model.Cell) (geometry, error) {
	g, err := geometryFor(cell)
	if err != nil {
		return g, err
	}
	g.capacity[sea], g.fraction[sea], g.tileArea[sea] = 0, 0, 0
	return g, nil
}
