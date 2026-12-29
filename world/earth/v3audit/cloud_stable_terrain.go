package v3audit

import (
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func (a *Auditor) checkCloudTerrainStable(g model.Grid, old, next v3.State, t v3.Trace, sites [][]exposure, ctx CloudAuditContext) error {
	inputs, err := a.cloudStableTerrainInputs(g, t, sites, ctx)
	if err != nil {
		return err
	}
	n := len(a.terrain)
	err = a.checkCloudStableTerrainPools(old, next, t, inputs, newCompactCloudTerrain(n))
	if err != errCloudTerrainNeedsWide {
		return err
	}
	// No writes to the candidate or its evidence have occurred. Reconstruct
	// from the same checked origins at arbitrary precision, not from a
	// partly computed narrow result.
	return a.checkCloudStableTerrainPools(old, next, t, inputs, newExactCloudTerrain(n))
}

func (a *Auditor) cloudStableTerrainInputs(g model.Grid, t v3.Trace, sites [][]exposure, ctx CloudAuditContext) ([]runoff.RunoffInput, error) {
	var inputs []runoff.RunoffInput
	for cell := range g.Cells {
		offers, err := offerFromRaw(t.Air.VaporKg[cell], ctx.Residual[cell])
		if err != nil {
			return nil, err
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
	ordinary, err := cloudMergeInputs(nil, inputs)
	if err != nil {
		return nil, err
	}
	actualOrdinary, err := cloudMergeInputs(nil, ctx.OrdinaryRunoff)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(ordinary, actualOrdinary) {
		return nil, fmt.Errorf("cloud audit: actual ordinary terrain source differs")
	}
	inputs, err = cloudMergeInputs(ctx.CloudRunoff, ordinary)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(inputs, ctx.MergedRunoff) {
		return nil, fmt.Errorf("cloud audit: cloud and ordinary origin were not merged once before intake")
	}
	if !slices.Equal(inputs, t.Plan.TerrainInputs) {
		return nil, fmt.Errorf("V3 audit: local terrain input lost/reassigned its actual dry or fixed-ice source")
	}
	return inputs, nil
}

func (a *Auditor) checkCloudStableTerrainPools(old, next v3.State, t v3.Trace, inputs []runoff.RunoffInput, stocks cloudTerrainLedger) error {
	for _, in := range inputs {
		parts, ok := a.origins[in.From]
		if !ok {
			return fmt.Errorf("V3 audit: actual source runoff has no proved same-origin raw intake")
		}
		if err := stocks.distribute(in.Parcel, parts); err != nil {
			return err
		}
	}
	for i, p := range t.Plan.RunoffIn {
		if !stocks.matches(i, p) {
			return stocks.mismatch(i, "terrain actual incoming parcel", p)
		}
	}
	if !slices.Equal(t.RunoffOpeningEvap, t.Runoff.Evaporation) || !slices.Equal(t.Runoff.Storage, next.Runoff) {
		return fmt.Errorf("V3 audit: terrain finalization changed original evaporation/storage")
	}
	for i, p := range old.Runoff {
		if !stocks.apply(i, p, false) {
			return errCloudTerrainNeedsWide
		}
	}
	for _, e := range t.RunoffOpeningEvap {
		i, ok := a.terrainIndex[e.NodeID]
		if !ok {
			return fmt.Errorf("unknown evaporating terrain source")
		}
		if !stocks.apply(i, e.LiquidParcel, true) {
			return errCloudTerrainNeedsWide
		}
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
	var headPlan []waterHeadTransfer
	if a.waterHead != nil {
		var err error
		headPlan, err = a.planWaterHeadTransfers(old, stocks)
		if err != nil {
			return err
		}
	}
	var transfers []runoff.SpillReceipt
	for i, p := range a.terrain {
		var kg int64
		var receiver runoff.Receiver
		if headPlan != nil {
			kg = headPlan[i].kg
			if kg == 0 {
				continue
			}
			switch to := headPlan[i].receiver; to {
			case waterHeadMarine:
				receiver = *p.next
			default:
				receiver = runoff.Receiver{Kind: runoff.SurfaceReceiver, NodeID: a.terrain[to-1].id}
			}
		} else {
			if p.capacity == nil || p.next == nil || !p.capacity.IsInt64() {
				continue
			}
			if p.capacity.Sign() < 0 {
				return fmt.Errorf("V3 audit: negative terrain capacity")
			}
			var ok bool
			kg, ok = stocks.excess(i, p.capacity.Int64())
			if !ok {
				return errCloudTerrainNeedsWide
			}
			if kg == 0 {
				continue
			}
			receiver = *p.next
			if receiver.Kind == runoff.MarineReceiver {
				open, err := a.cloudTerrainCoastOpen(p, old)
				if err != nil {
					return err
				}
				if !open {
					continue
				}
			}
		}
		parcel, err := stocks.transfer(i, kg)
		if err != nil {
			return err
		}
		transfer := runoff.SpillReceipt{FromSurfaceID: p.id, To: receiver, Parcel: parcel}
		if receiver.Kind == runoff.MarineReceiver {
			kind := wetstep.Runoff
			if p.origin.Surface == runoff.ShelfTopSurface {
				kind = wetstep.ShelfDrain
			}
			expected := wetstep.Posting{ReceiptID: fmt.Sprintf("runoff-v3/%s/%d/%d/%d", t.OpeningCut, p.id, receiver.BasinID, receiver.NodeID), SupportEvidenceID: p.marineRoute, SourceSurfaceID: p.id, Node: receiver.NodeID, Kind: kind, LiquidKg: kg, LiquidSensibleJ: parcel.SensibleJ, CounterpartHIntoNodeJ: parcel.SensibleJ, LocalRunoffOnly: p.localRunoffOnly}
			ack, ok := marine[p.id]
			if !ok || ack.Posting != expected {
				return fmt.Errorf("V3 audit: marine credit differs from independently reconstructed terrain parcel")
			}
			delete(marine, p.id)
			if !ack.Accepted {
				continue
			} // Rejection leaves both mass and cold at source.
		} else if receiver.Kind != runoff.SurfaceReceiver {
			return fmt.Errorf("V3 audit: unknown terrain receiver kind")
		}
		if !stocks.apply(i, parcel, true) {
			return errCloudTerrainNeedsWide
		}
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
			if !stocks.apply(i, p.Parcel, false) {
				return errCloudTerrainNeedsWide
			}
		}
	}
	for i, p := range next.Runoff {
		if !stocks.matches(i, p) {
			return stocks.mismatch(i, fmt.Sprintf("terrain node %d", a.terrain[i].id), p)
		}
	}
	return nil
}

// The coast is immutable, but eligibility is checked against the exact
// independently reconstructed five-pool head of the opening wet reservoir.
func (a *Auditor) cloudTerrainCoastOpen(p terrainPin, old v3.State) (bool, error) {
	n := p.next.NodeID
	if n < 0 || n >= len(a.wet.nodes) || n >= len(old.Wet.Nodes) {
		return false, fmt.Errorf("V3 audit: pinned terrain exit has no true wet node")
	}
	support := a.wet.nodes[n]
	class := wetstep.CertifiedOpen
	if p.localRunoffOnly {
		class = wetstep.UnknownClosed
	}
	if support.Class != class || support.SourceBasin != p.next.BasinID {
		return false, fmt.Errorf("V3 audit: pinned marine exit does not match its authorized wet support")
	}
	mm, err := simpleOpeningHeadMM(support, old.Wet.Nodes[n])
	if err != nil {
		return false, err
	}
	if p.localRunoffOnly {
		mm.Add(mm, number(p.initialHeadMM))
		if !mm.IsInt64() {
			return false, fmt.Errorf("V3 audit: local runoff head exceeds integer datum range")
		}
	}
	return mm.Cmp(number(p.sillMM)) < 0, nil
}
