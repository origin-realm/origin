package v3

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func (p *Physical) prepare(cut string, offer func(string, []runoff.Liquid, []runoff.Liquid, []runoff.EvaporationDemand) (*runoff.MarineOffer, error),
	g model.Grid, old State, forcing []model.Forcing, drivers []model.V2Drivers, requests []water.WaterV3Requests) (Prepared, error) {
	return p.prepareRunoff(func(before []runoff.Liquid, demand []runoff.EvaporationDemand) ([]runoff.EvaporationReceipt, error) {
		pre, err := offer(cut, before, make([]runoff.Liquid, len(before)), demand)
		if err != nil {
			return nil, err
		}
		return pre.Evaporation(), nil
	}, g, old, forcing, drivers, requests, nil)
}

func (p *Physical) prepareRunoff(quote func([]runoff.Liquid, []runoff.EvaporationDemand) ([]runoff.EvaporationReceipt, error),
	g model.Grid, old State, forcing []model.Forcing, drivers []model.V2Drivers, requests []water.WaterV3Requests, paid *[]runoff.EvaporationReceipt) (Prepared, error) {
	n := len(old.Dry)
	o := Prepared{Dry: make([]DryCell, n), Requests: requests, BareDemand: make([]model.WaterV2Demand, n),
		Surface: make([]heat.SurfaceResultV3, n), DryEvap: make([]water.DryPreparedV3, n),
		FixedHeat: make([]heat.FixedIceHeatV3, len(old.Ice)), IceEvap: make([]water.IceSupportPreparedV3, len(old.Ice)), RunoffDemand: make([]runoff.EvaporationDemand, len(old.Runoff))}
	for cell, c := range g.Cells {
		shares, err := p.partition(cell, requests[cell].Requested)
		if err != nil {
			return Prepared{}, err
		}
		bySite := make(map[int]model.WaterV2Demand, len(shares))
		for _, s := range shares {
			bySite[s.SiteID] = s.Requested
		}
		wetDemand := make(map[int]heat.WetDemandV3)
		for _, site := range p.sites[cell] {
			if site.kind == wetSource {
				wetDemand[site.index], err = wetEvapDemand(p.wet[site.index], old.Wet.Nodes[site.index], bySite[site.id].EvapKg)
				if err != nil {
					return Prepared{}, err
				}
			}
		}
		opening, err := p.heatOpening(cell, old)
		if err != nil {
			return Prepared{}, err
		}
		wet := make([]heat.WetSurfaceV3, 0, len(p.wetByCell[cell]))
		for _, node := range p.wetByCell[cell] {
			wet = append(wet, heat.WetSurfaceV3{Node: node, Support: p.wet[node], Stock: old.Wet.Nodes[node], Demand: wetDemand[node],
				SimpleFloatingSnow: old.Wet.Scheme == wetstep.SimpleStateScheme})
		}
		opening.ObserveFluxes = p.recordWet && len(wet) > 0 ||
			p.config.ObserveJulyExchange && IsJulyExchangeCell(drivers[cell].DayOfYear, cell) ||
			p.config.ObservePolarExchange && (c.LatitudeMilliDeg >= 80_000 || c.LatitudeMilliDeg <= -80_000)
		surface, err := p.thermal.SurfaceV3(c, forcing[cell], drivers[cell], opening, wet)
		if err != nil {
			return Prepared{}, fmt.Errorf("v3 surface parent %d: %w", cell, err)
		}
		o.Surface[cell] = surface
		o.Dry[cell] = old.Dry[cell]
		o.Dry[cell].Heat = DryHeat{Air: surface.Dry.Heat.Air, Land: surface.Dry.Heat.Land, FixedIce: surface.Dry.Heat.Ice}
		for _, w := range surface.Wet {
			o.LocalPosts = append(o.LocalPosts, w.Posts...)
		}
		thermal := make([]heat.FixedIceThermalSupportV3, 0, len(p.iceByCell[cell]))
		for _, index := range p.iceByCell[cell] {
			s := p.config.Ice.Supports[index]
			thermal = append(thermal, heat.FixedIceThermalSupportV3{ID: s.ID, Cell: cell, AreaM2: s.AreaM2, Shelf: s.Kind == water.ShelfIceSupport})
		}
		banks, err := heat.SplitFixedIceHeatV3(c, surface.Dry.Heat.Ice, thermal)
		if err != nil {
			return Prepared{}, err
		}
		for i, index := range p.iceByCell[cell] {
			o.FixedHeat[index] = banks[i]
		}
		landCooling, err := wideEnergy(surface.Dry.Bounds.LandCooling, c.AreaM2)
		if err != nil {
			return Prepared{}, err
		}
		for _, site := range p.sites[cell] {
			demand := bySite[site.id].EvapKg
			switch site.kind {
			case bareSource:
				o.BareDemand[cell] = bySite[site.id]
				paid, err := water.PrepareDryV3(site.area, old.Dry[cell].Water, demand, landCooling, landCooling)
				if err != nil {
					return Prepared{}, err
				}
				o.DryEvap[cell] = paid
				o.Dry[cell].Water = paid.Stock
				spent, err := addWide(paid.SnowEvapHeatJ, paid.LiquidEvapHeatJ)
				if err != nil {
					return Prepared{}, err
				}
				o.Dry[cell].Heat.Land, err = subtractWhole(o.Dry[cell].Heat.Land, spent, c.AreaM2)
				if err != nil {
					return Prepared{}, err
				}
				left, err := model.WideJFromBig(new(big.Int).Sub(landCooling.BigInt(), spent.BigInt()))
				if err != nil {
					return Prepared{}, err
				}
				if err = p.terrainEvapDemand(runoff.RunoffOrigin{CellID: cell, Surface: runoff.BareLandSurface, IceSupportID: -1}, demand-paid.SnowSublimated.Kg-paid.LiquidEvaporatedKg, left, o.RunoffDemand); err != nil {
					return Prepared{}, err
				}
			case iceSource:
				index := site.index
				s := p.config.Ice.Supports[index]
				bank := o.FixedHeat[index]
				paid, err := water.PrepareIceSupportV3(s, old.Ice[index], demand, bank.CoolingJ())
				if err != nil {
					return Prepared{}, err
				}
				bank, err = bank.PaySublimation(paid.HeatSpentJ)
				if err != nil {
					return Prepared{}, err
				}
				o.IceEvap[index] = paid
				o.FixedHeat[index] = bank
				kind := runoff.GroundedIceSurface
				if s.Kind == water.ShelfIceSupport {
					kind = runoff.ShelfTopSurface
				}
				if err = p.terrainEvapDemand(runoff.RunoffOrigin{CellID: cell, Surface: kind, IceSupportID: s.ID}, demand-paid.Sublimated.Kg, bank.CoolingJ(), o.RunoffDemand); err != nil {
					return Prepared{}, err
				}
			}
		}
		if c.BareLandAreaM2() == 0 {
			o.DryEvap[cell] = water.DryPreparedV3{Stock: old.Dry[cell].Water}
		}
	}
	receipts, err := quote(old.Runoff, o.RunoffDemand)
	if err != nil {
		return Prepared{}, err
	}
	iceIndex := make(map[int]int, len(p.config.Ice.Supports))
	for i, s := range p.config.Ice.Supports {
		iceIndex[s.ID] = i
	}
	for _, e := range receipts {
		index, exists := p.terrainIndex[e.NodeID]
		if !exists {
			return Prepared{}, fmt.Errorf("v3: terrain payment has no source reserve")
		}
		origin := p.terrainOrigin[index]
		c := g.Cells[origin.CellID]
		if origin.Surface == runoff.BareLandSurface {
			o.Dry[origin.CellID].Heat.Land, err = subtractWhole(o.Dry[origin.CellID].Heat.Land, e.CoolingSpentJ, c.AreaM2)
		} else {
			i, exists := iceIndex[origin.IceSupportID]
			if !exists {
				return Prepared{}, fmt.Errorf("v3: fixed pond evaporation has no private heat allocation")
			}
			o.FixedHeat[i], err = o.FixedHeat[i].PaySublimation(e.CoolingSpentJ)
		}
		if err != nil {
			return Prepared{}, err
		}
	}
	for cell, c := range g.Cells {
		var total model.WideJ
		for _, i := range p.iceByCell[cell] {
			total, err = addWide(total, o.FixedHeat[i].SensibleJ())
			if err != nil {
				return Prepared{}, err
			}
		}
		o.Dry[cell].Heat.FixedIce, err = model.EnergyFromWideJ(total, c.AreaM2)
		if err != nil {
			return Prepared{}, err
		}
	}
	if paid != nil {
		*paid = receipts
	}
	return o, nil
}

func (p *Physical) heatOpening(cell int, s State) (heat.DryOpeningV3, error) {
	c := p.config.Layout.Cells[cell]
	d := s.Dry[cell]
	w := model.WaterState{VaporKg: d.VaporKg, LandLiquidKg: d.Water.SoilLiquidKg, SnowKg: d.Water.Snow.Kg,
		PrecipRem: d.Water.Carry.PrecipRem, SnowfallRem: d.Water.Carry.SnowfallRem, EvapRem: d.Water.Carry.EvapRem}
	var ice model.V2IceState
	var landCold, shelfCold model.WideJ
	var err error
	ice.BareSnowSensible, err = model.EnergyFromWideJ(d.Water.Snow.ColdJ, c.AreaM2)
	if err != nil {
		return heat.DryOpeningV3{}, err
	}
	for _, i := range p.iceByCell[cell] {
		stock := s.Ice[i]
		support := p.config.Ice.Supports[i]
		if support.Kind == water.ShelfIceSupport {
			if stock.Snow.Kg > math.MaxInt64-w.NonLandSnowKg {
				return heat.DryOpeningV3{}, fmt.Errorf("v3: shelf snow projection overflows")
			}
			w.NonLandSnowKg += stock.Snow.Kg
			shelfCold, err = addWide(shelfCold, stock.Snow.ColdJ)
		} else {
			if stock.Snow.Kg > math.MaxInt64-w.SnowKg {
				return heat.DryOpeningV3{}, fmt.Errorf("v3: land snow projection overflows")
			}
			w.SnowKg += stock.Snow.Kg
			ice.LandIceSnowKg += stock.Snow.Kg
			landCold, err = addWide(landCold, stock.Snow.ColdJ)
		}
		if err != nil {
			return heat.DryOpeningV3{}, err
		}
	}
	ice.LandIceSnowSensible, err = model.EnergyFromWideJ(landCold, c.AreaM2)
	if err != nil {
		return heat.DryOpeningV3{}, err
	}
	ice.NonLandSnowSensible, err = model.EnergyFromWideJ(shelfCold, c.AreaM2)
	return heat.DryOpeningV3{Heat: d.Heat.Model(), Water: w, Ice: ice}, err
}

func wetEvapDemand(s wetstep.Support, n wetstep.NodeStock, requested int64) (heat.WetDemandV3, error) {
	if s.Class == wetstep.UnderFixedShelf {
		return heat.WetDemandV3{}, nil
	}
	if requested < 0 || s.AreaM2 <= 0 || s.AreaM2 > math.MaxInt64/900 {
		return heat.WetDemandV3{}, fmt.Errorf("v3: invalid wet evaporation support")
	}
	covered, err := shareMass(requested, min(s.AreaM2*900, n.Column.IceKg), 0, s.AreaM2*900)
	if err != nil {
		return heat.WetDemandV3{}, err
	}
	snow := min(covered, n.FloatingSnowKg)
	return heat.WetDemandV3{LiquidKg: requested - covered, SnowKg: snow, IceKg: covered - snow}, nil
}

func (p *Physical) terrainEvapDemand(origin runoff.RunoffOrigin, kg int64, grant model.WideJ, out []runoff.EvaporationDemand) error {
	if kg < 0 || grant.High < 0 {
		return fmt.Errorf("v3: evaporation borrowed an already paid source window")
	}
	parts := p.origins[origin]
	var total int64
	for _, x := range parts {
		total += x.area
	}
	if len(parts) == 0 || kg == 0 {
		return nil
	}
	var before int64
	for _, x := range parts {
		after := before + x.area
		request, err := shareMass(kg, after, before, total)
		if err != nil {
			return err
		}
		heat, err := shareWide(grant, after, before, total)
		if err != nil {
			return err
		}
		if out[x.index].RequestedKg != 0 || out[x.index].CoolingGrantJ != (model.WideJ{}) {
			return fmt.Errorf("v3: a terrain store was assigned two surface heat payers")
		}
		out[x.index] = runoff.EvaporationDemand{RequestedKg: request, CoolingGrantJ: heat}
		before = after
	}
	return nil
}
