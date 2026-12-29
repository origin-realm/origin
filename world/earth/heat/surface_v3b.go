package heat

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

// BeginSurfaceV3 applies the existing grey and sensible laws on B's fixed
// birth atmosphere. No daily ps, vapor target or radiation increment enters.
func (b *V3BThermal) BeginSurfaceV3(cell model.Cell, f model.Forcing, day model.V2Drivers, start DryOpeningV3) (DrySurfaceV3, error) {
	g, err := b.localGeometry(cell)
	if err != nil {
		return DrySurfaceV3{}, err
	}
	if day.DayOfYear < 1 || day.DayOfYear > daysPerYear || day.Physical.Present != 0 || f.WindMmS < 0 || f.WindMmS > 100_000 {
		return DrySurfaceV3{}, fmt.Errorf("heat V3-B: invalid day or a new daily forcing requires a distinct recipe")
	}
	if start.Water.OceanLiquidKg != 0 || start.Water.SeaIceKg != 0 || start.Ice.Iceberg.MassKg != 0 || start.Ice.Iceberg.Sensible != (model.Energy{}) {
		return DrySurfaceV3{}, fmt.Errorf("heat V3-B: marine matter must be supplied on wet supports")
	}
	sun, err := b.radiation.calendar.Lookup(cell.Row, day.DayOfYear-1, f.RSDSMwM2)
	if err != nil {
		return DrySurfaceV3{}, err
	}
	cover, err := v2HeatCover(cell, model.V2CellState{Physical: model.CellState{Water: start.Water}, Ice: start.Ice})
	if err != nil {
		return DrySurfaceV3{}, err
	}
	sw := absorbedShortwave(g, radiation{toaMW: sun.TOAMWPerM2, surfaceMW: sun.SurfaceMWPerM2}, cover)
	var absorbed [reservoirCount]model.Energy
	for i, q := range sw {
		absorbed[i] = amount(q*secondsPerPhysicsStep, g.area)
	}
	l := dailyLedger{area: g.area, state: unpack(start.Heat)}
	var observed DryExchangeTermsV3
	if start.ObserveFluxes {
		observed.Captured, l.observed = true, &observed
	}
	var bands V3RadiationTerms
	wind := float64(f.WindMmS) / 1000
	for range physicsSubsteps {
		t, err := g.temperatures(l.state)
		if err != nil {
			return DrySurfaceV3{}, err
		}
		radiateV2Surface(&l, g, t, model.PhysicalInputs{}, absorbed, false)
		l.add(&bands.AirSW, absorbed[air])
		l.add(&bands.AirLW, amount(airEmissivity*blackbody(t[air]-emissionHeightM*lapseKPerM)*secondsPerPhysicsStep, g.area))
		for _, i := range [...]int{land, ice} {
			l.add(&bands.SolidSW, absorbed[i])
			up := (g.fraction[i] * surfaceEmissivity) * blackbody(t[i])
			l.add(&bands.SolidLW, amount((1-airEmissivity)*up*secondsPerPhysicsStep, g.area))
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
	// SeaLevelAirPa is the shared wet-kernel field, not the scientific ps
	// level. Here its value is exactly B's unadjusted total surface pressure.
	return DrySurfaceV3{
		Heat: pack(l.state), Temp: reported(t), Bounds: bounds, Bands: bands, Exchange: observed,
		SurfaceSWMilliW: sun.SurfaceMWPerM2, TOASWMilliW: sun.TOAMWPerM2, UnrealizedSW: sun.UnrealizedMWPerM2,
		SeaLevelAirK: t[air] + g.airOffsetsK[sea], SeaLevelAirPa: g.pressurePa, SurfaceWindMS: wind,
		MarineDownLWWM2: v2DownwardLongwaveWPerM2(model.PhysicalInputs{}, t[air], g.airOffsetsK[sea]),
	}, nil
}

// SurfaceV3 quotes the same wet local operators as A, with B's recomputed
// dry temperature and pinned total pressure. Only the corresponding paid
// wet receipts authorize the dry counterpart already returned in Dry.Heat.
func (b *V3BThermal) SurfaceV3(cell model.Cell, f model.Forcing, day model.V2Drivers, start DryOpeningV3, wet []WetSurfaceV3) (SurfaceResultV3, error) {
	dry, err := b.BeginSurfaceV3(cell, f, day, start)
	if err != nil {
		return SurfaceResultV3{}, err
	}
	out := SurfaceResultV3{Dry: dry, Wet: make([]WetSurfaceReceiptV3, 0, len(wet))}
	if start.ObserveFluxes && len(wet) > 0 {
		out.AirBeforeMK = dry.Temp.AirMK
	}
	l := dailyLedger{area: cell.AreaM2}
	i := cell.Row*b.mesh.Cols + cell.Col
	var exposed, covered int64
	last := -1
	for _, w := range wet {
		if w.Node <= last || w.Support.Cell != i || w.Support.AreaM2 < 1 || w.Support.AreaM2 > cell.AreaM2-exposed-covered {
			return SurfaceResultV3{}, fmt.Errorf("heat V3-B: noncanonical wet support")
		}
		last = w.Node
		switch w.Support.Class {
		case wetstep.CertifiedOpen, wetstep.UnknownClosed:
			exposed += w.Support.AreaM2
		case wetstep.UnderFixedShelf:
			covered += w.Support.AreaM2
		default:
			return SurfaceResultV3{}, fmt.Errorf("heat V3-B: unknown wet support class")
		}
		p, err := quoteWetV3(cell.AreaM2, dry, w)
		if err != nil {
			return SurfaceResultV3{}, fmt.Errorf("heat V3-B wet node %d: %w", w.Node, err)
		}
		airJ, err := model.EnergyFromWideJ(p.AirSensibleJ, cell.AreaM2)
		if err != nil {
			return SurfaceResultV3{}, err
		}
		l.add(&out.Dry.Heat.Air, airJ)
		l.add(&out.Dry.Bands.WetSW, p.WetSW)
		l.add(&out.Dry.Bands.WetLW, p.WetLW)
		out.Wet = append(out.Wet, p)
	}
	if l.err != nil {
		return SurfaceResultV3{}, l.err
	}
	if !cell.JointKnown || exposed != cell.OpenSeaM2 || covered != cell.NonLandIceM2 {
		return SurfaceResultV3{}, fmt.Errorf("heat V3-B: wet supports do not cover the exact parent mask")
	}
	out.Dry.Temp, out.Dry.Bounds, err = b.DiagnoseDryV3(cell, out.Dry.Heat)
	return out, err
}

// DiagnoseDryV3 uses the same dry air capacity after a transfer as the
// preceding local flux quotation; it never falls back to the A hydrostat.
func (b *V3BThermal) DiagnoseDryV3(cell model.Cell, state model.HeatState) (model.Temperatures, model.WaterHeatBounds, error) {
	g, err := b.localGeometry(cell)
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
