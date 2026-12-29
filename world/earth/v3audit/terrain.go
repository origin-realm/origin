package v3audit

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func liquidPools(p runoff.Liquid) pools {
	var out pools
	out.mass[liquidPool].SetInt64(p.Kg)
	out.heat[liquidPool].Set(joules(p.SensibleJ))
	return out
}
func subtractLiquid(p *pools, parcel runoff.Liquid) {
	p.mass[liquidPool].Sub(&p.mass[liquidPool], number(parcel.Kg))
	p.heat[liquidPool].Sub(&p.heat[liquidPool], joules(parcel.SensibleJ))
}
func addLiquid(p *pools, parcel runoff.Liquid) {
	p.mass[liquidPool].Add(&p.mass[liquidPool], number(parcel.Kg))
	p.heat[liquidPool].Add(&p.heat[liquidPool], joules(parcel.SensibleJ))
}

// checkTerrain uses the bounded representation only while every intermediate
// is exact in its documented domain. A domain miss restarts the complete
// original independent big.Int check against the untouched original inputs.
func (a *Auditor) checkTerrain(g model.Grid, old, next v3.State, t v3.Trace, sites [][]exposure) error {
	if handled, err := a.checkTerrainCompact(g, old, next, t, sites); handled {
		return err
	}
	return a.checkTerrainExact805(g, old, next, t, sites)
}

// Original 805a1ce9 arbitrary-precision equations remain the full fallback.
// Shared audit prefix/codecs now reject invalid shapes and word overflow.
func (a *Auditor) checkTerrainExact805(g model.Grid, old, next v3.State, t v3.Trace, sites [][]exposure) error {
	var inputs []runoff.RunoffInput
	for cell, c := range g.Cells {
		requests := t.Prepared.Requests[cell].Requested
		requests.EvapKg = 0
		siteRequests, err := partition(requests, c.AreaM2, sites[cell])
		if err != nil {
			return fmt.Errorf("V3 audit partition source requests: %w", err)
		}
		offers, err := offerFromRaw(t.Air.VaporKg[cell], siteRequests)
		if err != nil {
			return err
		}
		for k, s := range sites[cell] {
			var origin runoff.RunoffOrigin
			var kg int64
			switch s.kind {
			case bareExposure:
				origin = runoff.RunoffOrigin{CellID: cell, Surface: runoff.BareLandSurface, IceSupportID: -1}
				kg = t.FinalDry.Water[cell].RunoffKg
			case fixedExposure:
				support := a.ice[s.index]
				kind := runoff.GroundedIceSurface
				if support.Kind == water.ShelfIceSupport {
					kind = runoff.ShelfTopSurface
				}
				origin = runoff.RunoffOrigin{CellID: cell, Surface: kind, IceSupportID: support.ID}
				q := offers[k].Requested
				f := t.Ice[s.index].Flux
				kg = q.RainKg + q.DewKg - f.Frost.Kg + f.Melted.Kg
			default:
				continue
			}
			if kg > 0 {
				inputs = append(inputs, runoff.RunoffInput{From: origin, Parcel: runoff.Liquid{Kg: kg}})
			}
		}
	}
	if !slices.Equal(inputs, t.Plan.TerrainInputs) {
		return fmt.Errorf("V3 audit: local terrain input lost/reassigned its actual dry or fixed-ice source")
	}
	return a.checkExactTerrainRunoff(old, next, t, inputs)
}

// checkExactTerrainRunoff reconstructs intake and transfers from the inputs
// each caller has independently checked against its source evidence.
func (a *Auditor) checkExactTerrainRunoff(old, next v3.State, t v3.Trace, inputs []runoff.RunoffInput) error {
	local := make([]terrainLiquid, len(a.terrain))
	for _, in := range inputs {
		parts, ok := a.origins[in.From]
		if !ok {
			return fmt.Errorf("V3 audit: actual source runoff has no proved same-origin raw intake")
		}
		var total, through, priorMass int64
		for _, p := range parts {
			total += p.area
		}
		remainingMass := in.Parcel.Kg
		remainingJ := joules(in.Parcel.SensibleJ)
		for _, p := range parts {
			through += p.area
			prefix, err := share(in.Parcel.Kg, through, total)
			if err != nil {
				return fmt.Errorf("V3 audit divide cumulative mass: %w", err)
			}
			kg := prefix - priorMass
			priorMass = prefix
			if kg == 0 {
				continue
			}
			j := new(big.Int).Quo(new(big.Int).Mul(remainingJ, number(kg)), number(remainingMass))
			local[p.index].mass.Add(&local[p.index].mass, number(kg))
			local[p.index].sensible.Add(&local[p.index].sensible, j)
			remainingJ.Sub(remainingJ, j)
			remainingMass -= kg
		}
		if remainingMass != 0 || remainingJ.Sign() != 0 {
			return fmt.Errorf("V3 audit: same-origin terrain intake lost exact parcel remainder")
		}
	}
	for i, p := range t.Plan.RunoffIn {
		if !local[i].matches(p) {
			return local[i].mismatch("terrain actual incoming parcel", p)
		}
	}
	if !slices.Equal(t.RunoffOpeningEvap, t.Runoff.Evaporation) || !slices.Equal(t.Runoff.Storage, next.Runoff) {
		return fmt.Errorf("V3 audit: terrain finalization changed original evaporation/storage")
	}
	stocks := make([]terrainLiquid, len(a.terrain))
	for i, p := range old.Runoff {
		stocks[i].setLiquid(p)
		stocks[i].add(&local[i])
	}
	for _, e := range t.RunoffOpeningEvap {
		i, ok := a.terrainIndex[e.NodeID]
		if !ok {
			return fmt.Errorf("unknown evaporating terrain source")
		}
		stocks[i].subtractParcel(e.LiquidParcel)
	}
	marine := make(map[int]wetstep.PostingReceipt)
	for _, p := range t.Wet.Postings {
		if p.Kind == wetstep.Runoff || p.Kind == wetstep.ShelfDrain {
			if _, exists := marine[p.SourceSurfaceID]; exists {
				return fmt.Errorf("V3 audit: duplicate marine transfer from one actual terrain source")
			}
			marine[p.SourceSurfaceID] = p
		}
	}
	var transfers []runoff.SpillReceipt
	for i, p := range a.terrain {
		if p.capacity == nil || p.next == nil || !p.capacity.IsInt64() {
			continue
		}
		if p.capacity.Sign() < 0 {
			return fmt.Errorf("V3 audit: negative terrain capacity")
		}
		kg := max(0, stocks[i].mass.Int64()-p.capacity.Int64())
		if kg == 0 {
			continue
		}
		if p.next.Kind == runoff.MarineReceiver {
			n := p.next.NodeID
			if n < 0 || n >= len(a.wet.nodes) {
				return fmt.Errorf("V3 audit: pinned terrain exit has no true wet node")
			}
			support := a.wet.nodes[n]
			if support.Class != wetstep.CertifiedOpen || support.SourceBasin != p.next.BasinID {
				return fmt.Errorf("V3 audit: pinned marine exit is not certified ocean")
			}
			load := stockPools(old.Wet.Nodes[n])
			mm := difference(load.water(), multiply(support.AreaM2, 50_000))
			mm.Div(mm, number(support.AreaM2)) // Floor for negative heads, not truncation.
			if mm.Cmp(number(p.sillMM)) >= 0 {
				continue
			}
		}
		parcelJ := new(big.Int).Quo(new(big.Int).Mul(&stocks[i].sensible, number(kg)), &stocks[i].mass)
		parcelSensibleJ, err := encodeWords(parcelJ)
		if err != nil {
			return fmt.Errorf("V3 audit encode exact joules: %w", err)
		}
		parcel := runoff.Liquid{Kg: kg, SensibleJ: parcelSensibleJ}
		transfer := runoff.SpillReceipt{FromSurfaceID: p.id, To: *p.next, Parcel: parcel}
		if p.next.Kind == runoff.MarineReceiver {
			kind := wetstep.Runoff
			if p.origin.Surface == runoff.ShelfTopSurface {
				kind = wetstep.ShelfDrain
			}
			expected := wetstep.Posting{ReceiptID: fmt.Sprintf("runoff-v3/%s/%d/%d/%d", t.OpeningCut, p.id, p.next.BasinID, p.next.NodeID), SupportEvidenceID: p.marineRoute, SourceSurfaceID: p.id, Node: p.next.NodeID, Kind: kind, LiquidKg: kg, LiquidSensibleJ: parcel.SensibleJ, CounterpartHIntoNodeJ: parcel.SensibleJ}
			ack, ok := marine[p.id]
			if !ok || ack.Posting != expected {
				return fmt.Errorf("V3 audit: marine credit differs from independently reconstructed terrain parcel")
			}
			delete(marine, p.id)
			if !ack.Accepted {
				continue
			} // Rejection leaves both mass and cold at source.
		} else if p.next.Kind != runoff.SurfaceReceiver {
			return fmt.Errorf("V3 audit: unknown terrain receiver kind")
		}
		stocks[i].subtractParcel(parcel)
		transfers = append(transfers, transfer)
	}
	if len(marine) != 0 {
		return fmt.Errorf("V3 audit: marine inflow lacks a paid original terrain source")
	}
	if !slices.Equal(transfers, t.Runoff.Transfers) {
		return fmt.Errorf("V3 audit: terrain transfer law/order/actual parcels differ")
	}
	for _, p := range transfers {
		if p.To.Kind == runoff.SurfaceReceiver {
			i, ok := a.terrainIndex[p.To.NodeID]
			if !ok {
				return fmt.Errorf("V3 audit: terrain transfer targets wrong independent pool")
			}
			stocks[i].addParcel(p.Parcel)
		}
	}
	for i, p := range next.Runoff {
		if !stocks[i].matches(p) {
			return stocks[i].mismatch(fmt.Sprintf("terrain node %d", a.terrain[i].id), p)
		}
	}
	return nil
}
