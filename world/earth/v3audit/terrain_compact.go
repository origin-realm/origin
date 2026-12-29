package v3audit

import (
	"fmt"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// The index is zero-default and each slot is created only after actual input,
// evaporation, a paid outgoing transfer, or an incoming surface transfer.
// Unchanged stocks borrow values (not mutable memory) from the original cut.
// No node owns big.Int backing words on this bounded path.
type terrainCompactEntry struct {
	local int64
	stock runoff.Liquid
}

type terrainCompactLedger struct {
	index   []uint32
	entries []terrainCompactEntry
	old     []runoff.Liquid
}

func newTerrainCompactLedger(old []runoff.Liquid) *terrainCompactLedger {
	return &terrainCompactLedger{index: make([]uint32, len(old)), old: old}
}

func (s *terrainCompactLedger) ensure(i int) (*terrainCompactEntry, bool) {
	if i < 0 || i >= len(s.index) {
		return nil, false
	}
	if slot := s.index[i]; slot != 0 {
		return &s.entries[int(slot)-1], true
	}
	if uint64(len(s.entries)) >= uint64(math.MaxUint32) {
		return nil, false
	}
	s.entries = append(s.entries, terrainCompactEntry{stock: s.old[i]})
	s.index[i] = uint32(len(s.entries))
	return &s.entries[len(s.entries)-1], true
}

func (s *terrainCompactLedger) local(i int) int64 {
	if slot := s.index[i]; slot != 0 {
		return s.entries[int(slot)-1].local
	}
	return 0
}

func (s *terrainCompactLedger) stock(i int) runoff.Liquid {
	if slot := s.index[i]; slot != 0 {
		return s.entries[int(slot)-1].stock
	}
	return s.old[i]
}

func (s *terrainCompactLedger) addLocal(i int, kg int64) bool {
	p, ok := s.ensure(i)
	if !ok {
		return false
	}
	local, ok := terrainCompactAdd(p.local, kg)
	if !ok {
		return false
	}
	mass, ok := terrainCompactAdd(p.stock.Kg, kg)
	if !ok {
		return false
	}
	p.local, p.stock.Kg = local, mass
	return true
}

func (s *terrainCompactLedger) parcel(i int, value runoff.Liquid, subtract bool) bool {
	if value == (runoff.Liquid{}) {
		return i >= 0 && i < len(s.index)
	}
	p, ok := s.ensure(i)
	if !ok {
		return false
	}
	var mass int64
	var heat model.WideJ
	if subtract {
		mass, ok = terrainCompactSubtract(p.stock.Kg, value.Kg)
	} else {
		mass, ok = terrainCompactAdd(p.stock.Kg, value.Kg)
	}
	if !ok {
		return false
	}
	heat, ok = terrainCompactHeat(p.stock.SensibleJ, value.SensibleJ, subtract)
	if !ok {
		return false
	}
	p.stock = runoff.Liquid{Kg: mass, SensibleJ: heat}
	return true
}

func terrainCompactAdd(a, b int64) (int64, bool) {
	return auditwhole.Add64(a, b)
}

func terrainCompactSubtract(a, b int64) (int64, bool) {
	return auditwhole.Sub64(a, b)
}

// This is independent audit arithmetic on the stored words, not a call to
// the producer's WideJ codec/add/split routines. Overflow requests a complete
// rerun of the original arbitrary-precision checker, never acceptance.
func terrainCompactHeat(a, b model.WideJ, subtract bool) (model.WideJ, bool) {
	return auditwhole.CompactHeat(a, b, subtract)
}

// Exact positive prefix share. Invalid geometry/overflow falls back to the
// unchanged checker, including its original errors or exceptional behavior.
func terrainCompactShare(value, part, total int64) (int64, bool) {
	return auditwhole.CompactShare(value, part, total)
}

// Signed-128 J times nonnegative signed-64 kg uses an exact three-word
// magnitude (at most 190 significant bits). Division by a positive signed-64
// mass is long division with the remainder carried at every word. Restoring
// the sign implements big.Int.Quo's truncation toward zero, also at -2^127.
func terrainCompactParcel(j model.WideJ, kg, mass int64) (model.WideJ, bool) {
	return auditwhole.CompactParcel(j, kg, mass)
}

func terrainCompactMismatch(name string, actual, expected runoff.Liquid) error {
	var original terrainLiquid
	original.setLiquid(expected)
	return original.mismatch(name, actual)
}

func (a *Auditor) checkTerrainCompact(g model.Grid, old, next v3.State, t v3.Trace, sites [][]exposure) (bool, error) {
	// Shape anomalies keep the old check's behavior rather than acquiring a
	// new fast-path error, even for direct package-local callers.
	if len(old.Runoff) != len(a.terrain) || len(next.Runoff) != len(a.terrain) || len(t.Plan.RunoffIn) != len(a.terrain) {
		return false, nil
	}
	var inputs []runoff.RunoffInput
	for cell, c := range g.Cells {
		requests := t.Prepared.Requests[cell].Requested
		requests.EvapKg = 0
		siteRequests, err := partition(requests, c.AreaM2, sites[cell])
		if err != nil {
			return true, fmt.Errorf("V3 audit partition source requests: %w", err)
		}
		offers, err := offerFromRaw(t.Air.VaporKg[cell], siteRequests)
		if err != nil {
			return true, err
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
		return true, fmt.Errorf("V3 audit: local terrain input lost/reassigned its actual dry or fixed-ice source")
	}
	local := newTerrainCompactLedger(old.Runoff)
	for _, in := range inputs {
		parts, ok := a.origins[in.From]
		if !ok {
			return true, fmt.Errorf("V3 audit: actual source runoff has no proved same-origin raw intake")
		}
		// Reconstructed inputs above own exactly zero J; the checked trace
		// must equal them before this shortcut is entered.
		if in.Parcel.Kg <= 0 || in.Parcel.SensibleJ != (model.WideJ{}) {
			return false, nil
		}
		var total, through, priorMass int64
		for _, p := range parts {
			var valid bool
			if p.area <= 0 {
				return false, nil
			}
			total, valid = terrainCompactAdd(total, p.area)
			if !valid {
				return false, nil
			}
		}
		remainingMass := in.Parcel.Kg
		for _, p := range parts {
			var valid bool
			through, valid = terrainCompactAdd(through, p.area)
			if !valid {
				return false, nil
			}
			prefix, valid := terrainCompactShare(in.Parcel.Kg, through, total)
			if !valid {
				return false, nil
			}
			kg, valid := terrainCompactSubtract(prefix, priorMass)
			if !valid || kg < 0 || kg > remainingMass {
				return false, nil
			}
			priorMass = prefix
			if kg == 0 {
				continue
			}
			if !local.addLocal(p.index, kg) {
				return false, nil
			}
			remainingMass -= kg
		}
		if remainingMass != 0 {
			return true, fmt.Errorf("V3 audit: same-origin terrain intake lost exact parcel remainder")
		}
	}
	for i, p := range t.Plan.RunoffIn {
		expected := runoff.Liquid{Kg: local.local(i)}
		if p != expected {
			return true, terrainCompactMismatch("terrain actual incoming parcel", p, expected)
		}
	}
	if !slices.Equal(t.RunoffOpeningEvap, t.Runoff.Evaporation) || !slices.Equal(t.Runoff.Storage, next.Runoff) {
		return true, fmt.Errorf("V3 audit: terrain finalization changed original evaporation/storage")
	}
	stocks := local
	for _, e := range t.RunoffOpeningEvap {
		i, ok := a.terrainIndex[e.NodeID]
		if !ok {
			return true, fmt.Errorf("unknown evaporating terrain source")
		}
		if !stocks.parcel(i, e.LiquidParcel, true) {
			return false, nil
		}
	}
	marine := make(map[int]wetstep.PostingReceipt)
	for _, p := range t.Wet.Postings {
		if p.Kind == wetstep.Runoff || p.Kind == wetstep.ShelfDrain {
			if _, exists := marine[p.SourceSurfaceID]; exists {
				return true, fmt.Errorf("V3 audit: duplicate marine transfer from one actual terrain source")
			}
			marine[p.SourceSurfaceID] = p
		}
	}
	var transfers []runoff.SpillReceipt
	for i, p := range a.terrain {
		if p.capacity == nil || p.next == nil {
			continue
		}
		if !p.capacity.IsInt64() {
			return false, nil
		}
		if p.capacity.Sign() < 0 {
			return true, fmt.Errorf("V3 audit: negative terrain capacity")
		}
		stock := stocks.stock(i)
		excess, valid := terrainCompactSubtract(stock.Kg, p.capacity.Int64())
		if !valid {
			return false, nil
		}
		kg := max(0, excess)
		if kg == 0 {
			continue
		}
		if p.next.Kind == runoff.MarineReceiver {
			n := p.next.NodeID
			if n < 0 || n >= len(a.wet.nodes) {
				return true, fmt.Errorf("V3 audit: pinned terrain exit has no true wet node")
			}
			support := a.wet.nodes[n]
			if support.Class != wetstep.CertifiedOpen || support.SourceBasin != p.next.BasinID {
				return true, fmt.Errorf("V3 audit: pinned marine exit is not certified ocean")
			}
			load := stockPools(old.Wet.Nodes[n])
			mm := difference(load.water(), multiply(support.AreaM2, 50_000))
			mm.Div(mm, number(support.AreaM2)) // Floor for negative heads, not truncation.
			if mm.Cmp(number(p.sillMM)) >= 0 {
				continue
			}
		}
		parcelJ, valid := terrainCompactParcel(stock.SensibleJ, kg, stock.Kg)
		if !valid {
			return false, nil
		}
		parcel := runoff.Liquid{Kg: kg, SensibleJ: parcelJ}
		transfer := runoff.SpillReceipt{FromSurfaceID: p.id, To: *p.next, Parcel: parcel}
		if p.next.Kind == runoff.MarineReceiver {
			kind := wetstep.Runoff
			if p.origin.Surface == runoff.ShelfTopSurface {
				kind = wetstep.ShelfDrain
			}
			expected := wetstep.Posting{ReceiptID: fmt.Sprintf("runoff-v3/%s/%d/%d/%d", t.OpeningCut, p.id, p.next.BasinID, p.next.NodeID), SupportEvidenceID: p.marineRoute, SourceSurfaceID: p.id, Node: p.next.NodeID, Kind: kind, LiquidKg: kg, LiquidSensibleJ: parcel.SensibleJ, CounterpartHIntoNodeJ: parcel.SensibleJ}
			ack, ok := marine[p.id]
			if !ok || ack.Posting != expected {
				return true, fmt.Errorf("V3 audit: marine credit differs from independently reconstructed terrain parcel")
			}
			delete(marine, p.id)
			if !ack.Accepted {
				continue
			} // Rejection leaves both mass and cold at source.
		} else if p.next.Kind != runoff.SurfaceReceiver {
			return true, fmt.Errorf("V3 audit: unknown terrain receiver kind")
		}
		if !stocks.parcel(i, parcel, true) {
			return false, nil
		}
		transfers = append(transfers, transfer)
	}
	if len(marine) != 0 {
		return true, fmt.Errorf("V3 audit: marine inflow lacks a paid original terrain source")
	}
	if !slices.Equal(transfers, t.Runoff.Transfers) {
		return true, fmt.Errorf("V3 audit: terrain transfer law/order/actual parcels differ")
	}
	for _, p := range transfers {
		if p.To.Kind == runoff.SurfaceReceiver {
			i, ok := a.terrainIndex[p.To.NodeID]
			if !ok {
				return true, fmt.Errorf("V3 audit: terrain transfer targets wrong independent pool")
			}
			if !stocks.parcel(i, p.Parcel, false) {
				return false, nil
			}
		}
	}
	for i, p := range next.Runoff {
		expected := stocks.stock(i)
		if p != expected {
			return true, terrainCompactMismatch(fmt.Sprintf("terrain node %d", a.terrain[i].id), p, expected)
		}
	}
	return true, nil
}
