package v3

import (
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/flora"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func (p *Physical) finalize(g model.Grid, _ State, e Prepared, a model.AirTransfer, plan Planned, wet wetstep.Result, _ runoff.SpillResult, _ []water.IceSupportResultV3, _ []model.Forcing, drivers []model.V2Drivers) (DryFinalization, error) {
	n := len(g.Cells)
	if len(plan.DryAfterLocal) != n || len(plan.Condensation) != n || len(plan.DrySettled) != n || len(plan.BareDeposits) != n {
		return DryFinalization{}, fmt.Errorf("v3: final local source plan is incomplete")
	}
	o := DryFinalization{Cells: slices.Clone(plan.DryAfterLocal), Temperature: make([]model.Temperatures, n), Water: slices.Clone(plan.DrySettled),
		BareDeposits: slices.Clone(plan.BareDeposits), Condensation: make([]CondensationReceipt, n), Flora: make([]model.FloraDay, n)}
	acks := make(map[string]wetstep.PostingReceipt, len(wet.Postings))
	for _, ack := range wet.Postings {
		if _, seen := acks[ack.ReceiptID]; seen {
			return DryFinalization{}, fmt.Errorf("v3: repeated final wet receipt")
		}
		acks[ack.ReceiptID] = ack
	}
	for cell, c := range g.Cells {
		cp := plan.Condensation[cell]
		if cp.Cell != cell {
			return DryFinalization{}, fmt.Errorf("v3: parent condensation plan moved identity")
		}
		confirmed := slices.Clone(cp.ConfirmedLocal)
		index := make(map[int]int, len(confirmed))
		for i, s := range confirmed {
			if _, seen := index[s.SiteID]; seen {
				return DryFinalization{}, fmt.Errorf("v3: duplicate local deposition site")
			}
			index[s.SiteID] = i
		}
		for _, group := range cp.WetDeposits {
			i, exists := index[group.SiteID]
			if !exists || len(group.ReceiptIDs) == 0 {
				return DryFinalization{}, fmt.Errorf("v3: wet source payment lost its atmosphere site")
			}
			accepted := 0
			for _, id := range group.ReceiptIDs {
				ack, exists := acks[id]
				if !exists {
					return DryFinalization{}, fmt.Errorf("v3: missing final wet deposition receipt %q", id)
				}
				if ack.Accepted {
					accepted++
				}
			}
			if accepted == 0 {
				continue
			}
			if accepted != len(group.ReceiptIDs) {
				return DryFinalization{}, fmt.Errorf("v3: a wet material/heat pair was only partly accepted")
			}
			var err error
			confirmed[i].Requested, err = addDemand(confirmed[i].Requested, group.Paid)
			if err != nil {
				return DryFinalization{}, err
			}
			o.Cells[cell].Heat.Air, err = addWhole(o.Cells[cell].Heat.Air, group.AirHeatJ, c.AreaM2)
			if err != nil {
				return DryFinalization{}, err
			}
		}
		remaining, paid, err := water.ResolveCondensationV3(a.VaporKg[cell], cp.Offers, confirmed)
		if err != nil {
			return DryFinalization{}, err
		}
		o.Cells[cell].VaporKg = remaining
		o.Condensation[cell] = CondensationReceipt{Cell: cell, Offers: slices.Clone(cp.Offers), Confirmed: confirmed, RemainingVaporKg: remaining, Paid: paid}
		temp, _, err := p.thermal.DiagnoseDryV3(c, o.Cells[cell].Heat.Model())
		if err != nil {
			return DryFinalization{}, err
		}
		o.Temperature[cell] = temp
		waterDay := model.WaterDay{State: model.WaterState{VaporKg: remaining, LandLiquidKg: o.Cells[cell].Water.SoilLiquidKg, SnowKg: o.Cells[cell].Water.Snow.Kg}, LandCapacityKg: c.BareLandAreaM2() * 150}
		plants, err := flora.StepV2(c, temp, e.Surface[cell].Dry.SurfaceSWMilliW, waterDay, e.Dry[cell].Flora, drivers[cell].CO2MilliPPM)
		if err != nil {
			return DryFinalization{}, err
		}
		o.Flora[cell] = plants
		o.Cells[cell].Flora = plants.State
	}
	return o, nil
}

func addDemand(a, b model.WaterV2Demand) (model.WaterV2Demand, error) {
	var out model.WaterV2Demand
	var err error
	out.RainKg, err = sumMass(a.RainKg, b.RainKg)
	if err != nil {
		return out, err
	}
	out.SnowKg, err = sumMass(a.SnowKg, b.SnowKg)
	if err != nil {
		return out, err
	}
	out.DewKg, err = sumMass(a.DewKg, b.DewKg)
	if err != nil {
		return out, err
	}
	out.EvapKg, err = sumMass(a.EvapKg, b.EvapKg)
	return out, err
}

type SurfaceSite struct {
	ID, Cell          int
	Kind              string
	SourceID, WetNode int
	AreaM2            int64
}

// Sites is a read-only diagnostic map; its deterministic order is derived
// from immutable parent masks, fixed supports and wet topology, not a cut.
func (p *Physical) Sites() []SurfaceSite {
	var out []SurfaceSite
	for _, sites := range p.sites {
		for _, s := range sites {
			x := SurfaceSite{ID: s.id, Cell: s.cell, AreaM2: s.area, SourceID: -1, WetNode: -1}
			switch s.kind {
			case bareSource:
				x.Kind = "bare"
			case iceSource:
				source := p.config.Ice.Supports[s.index]
				x.SourceID = source.ID
				x.Kind = "grounded-ice"
				if source.Kind == water.ShelfIceSupport {
					x.Kind = "fixed-shelf"
				}
			case wetSource:
				x.Kind = "wet"
				x.WetNode = s.index
			}
			out = append(out, x)
		}
	}
	return out
}
