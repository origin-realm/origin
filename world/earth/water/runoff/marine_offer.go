package runoff

import (
	"fmt"
	"slices"
)

// MarineBinding certifies one surface outlet into one wet node and basin.
// SillMM and the opening MarineHead must share the terrain reference datum.
type MarineBinding struct {
	FromSurfaceID     int
	To                Receiver
	SupportEvidenceID string
	SillMM            int64
	ShelfDrain        bool
	// LocalRunoffOnly admits only the paired land debit into a specifically
	// authorized closed wet node. It does not certify ocean connectivity.
	LocalRunoffOnly bool  `json:"local_runoff_only,omitempty"`
	InitialHeadMM   int64 `json:"initial_head_mm,omitempty"` // surveyed D0 reference for this local outlet only
}

// MarinePosting is a candidate water-side debit. The receiving wet step
// gets the same kilograms and liquid-reference joules as a paired credit.
type MarinePosting struct {
	ReceiptID, SupportEvidenceID string
	FromSurfaceID                int
	To                           Receiver
	ShelfDrain                   bool
	LocalRunoffOnly              bool `json:"local_runoff_only,omitempty"`
	Parcel                       Liquid
}

type MarineAck struct {
	MarinePosting
	Accepted bool
	Reason   string
}

// MarineOffer is an immutable, uncommitted result against one opening cut.
// Commit the resolved land result and the corresponding wetstep result in
// the same native action: neither QuoteSources nor this offer changes state.
type MarineOffer struct {
	cut        string
	index      map[int]int
	result     SpillResult
	postings   []MarinePosting
	byTransfer map[int]MarinePosting
}

// MarineBindings exports exactly the selected, source-proved raw D4 shore
// paths and any separately authorized local wet intakes. Neither a modeled
// coarse sea fraction nor a closed wet label can create a binding by itself.
func (b RunoffBinding) MarineBindings() []MarineBinding {
	var routes []MarineBinding
	for _, node := range b.Graph.Nodes {
		if node.Next == nil || node.Next.Kind != MarineReceiver {
			continue
		}
		route := MarineBinding{
			FromSurfaceID: node.ID, To: *node.Next, SillMM: node.Members[0].ElevationMM,
			ShelfDrain: node.Surface == ShelfTopSurface,
			SupportEvidenceID: fmt.Sprintf("orog-d4/%s/%d/%d/%d/%d", b.SourceSHA256,
				node.ID, node.Exit.ToMeshID, node.Next.BasinID, node.Next.NodeID),
		}
		if b.Drainage != nil {
			if local, exists := b.Drainage.localOutlets[node.ID]; exists {
				route.LocalRunoffOnly = true
				route.SillMM, route.InitialHeadMM = *local.SillMM, *local.InitialHeadMM
				route.SupportEvidenceID = fmt.Sprintf("lgm-local/%s/%d/%d/%d/%d", b.SourceSHA256,
					node.ID, node.Exit.ToMeshID, node.Next.BasinID, node.Next.NodeID)
			}
		}
		routes = append(routes, route)
	}
	return routes
}

func (e *SpillEngine) OfferMarine(cut string, before, localIn []Liquid, evap []EvaporationDemand,
	routes []MarineBinding, heads []MarineHead) (*MarineOffer, error) {
	allowed, err := marineOutward(e.index, routes, heads, e.validMarineBinding)
	if err != nil {
		return nil, err
	}
	result, err := e.advance(before, localIn, evap, func(plan SpillPlan) bool {
		_, ok := allowed[plan.NodeID]
		return ok
	})
	if err != nil {
		return nil, err
	}
	return newMarineOffer(cut, e.index, result, allowed)
}

func (e *SpillEngine) validMarineBinding(i int, route MarineBinding) bool {
	next := e.plans[i].Next
	if next == nil || *next != route.To {
		return false
	}
	if e.fixedMarine != nil {
		want, exists := e.fixedMarine[e.plans[i].NodeID]
		return exists && want == route
	}
	if e.surface == nil {
		return !route.LocalRunoffOnly
	}
	want, exists := e.surface.marine[e.plans[i].NodeID]
	return exists && want == route
}

func (h *DepressionHierarchy) OfferMarine(cut string, before, localIn []Liquid, evap []EvaporationDemand,
	routes []MarineBinding, heads []MarineHead) (*MarineOffer, error) {
	validOutlet := func(id int, route MarineBinding) bool {
		layer := h.layers[id]
		return !route.LocalRunoffOnly && layer.Exit != nil && *layer.Exit == route.To && layer.SpillMM == route.SillMM
	}
	allowed, err := marineOutward(h.index, routes, heads, validOutlet)
	if err != nil {
		return nil, err
	}
	result, err := h.settle(before, localIn, evap, heads, func(id int) bool {
		_, ok := allowed[id]
		return ok
	})
	if err != nil {
		return nil, err
	}
	for _, held := range result.Held {
		result.HeldLiquid = append(result.HeldLiquid, HeldLiquid{NodeID: held.NodeID, Kg: held.Kg,
			Reason: "marine head or outlet unconfirmed"})
	}
	return newMarineOffer(cut, h.index, result.SpillResult, allowed)
}

func marineOutward(index map[int]int, routes []MarineBinding, heads []MarineHead,
	validOutlet func(int, MarineBinding) bool) (map[int]MarineBinding, error) {
	levels := make(map[Receiver]MarineHead, len(heads))
	wetSeen := make(map[int]bool, len(heads))
	for _, head := range heads {
		if head.Kind != MarineReceiver || head.NodeID < 0 || head.BasinID < 0 || wetSeen[head.NodeID] {
			return nil, fmt.Errorf("runoff: invalid or duplicate wet opening head")
		}
		wetSeen[head.NodeID] = true
		levels[head.Receiver] = head
	}
	allowed := make(map[int]MarineBinding, len(routes))
	sourceSeen := make(map[int]bool, len(routes))
	evidenceSeen := make(map[string]bool, len(routes))
	for _, route := range routes {
		i, exists := index[route.FromSurfaceID]
		if !exists || route.To.Kind != MarineReceiver || route.To.NodeID < 0 || route.To.BasinID < 0 ||
			route.SupportEvidenceID == "" || evidenceSeen[route.SupportEvidenceID] ||
			sourceSeen[route.FromSurfaceID] || !validOutlet(i, route) {
			return nil, fmt.Errorf("runoff: invalid, duplicate, or unproved marine binding for source %d", route.FromSurfaceID)
		}
		sourceSeen[route.FromSurfaceID] = true
		evidenceSeen[route.SupportEvidenceID] = true
		if head := levels[route.To]; head.Known && head.LevelMM < route.SillMM {
			allowed[route.FromSurfaceID] = route
		}
	}
	return allowed, nil
}

func newMarineOffer(cut string, index map[int]int, result SpillResult, allowed map[int]MarineBinding) (*MarineOffer, error) {
	if cut == "" {
		return nil, fmt.Errorf("runoff: marine offer has no authoritative opening cut")
	}
	offer := &MarineOffer{cut: cut, index: index, result: result, byTransfer: make(map[int]MarinePosting)}
	for i, transfer := range result.Transfers {
		if transfer.To.Kind != MarineReceiver {
			continue
		}
		route, ok := allowed[transfer.FromSurfaceID]
		if !ok || route.To != transfer.To {
			return nil, fmt.Errorf("runoff: marine debit lacks its exact opening wet support")
		}
		posting := MarinePosting{
			ReceiptID: fmt.Sprintf("runoff-v3/%s/%d/%d/%d", cut,
				transfer.FromSurfaceID, transfer.To.BasinID, transfer.To.NodeID),
			SupportEvidenceID: route.SupportEvidenceID, FromSurfaceID: transfer.FromSurfaceID,
			To: transfer.To, ShelfDrain: route.ShelfDrain, LocalRunoffOnly: route.LocalRunoffOnly, Parcel: transfer.Parcel,
		}
		offer.byTransfer[i] = posting
		offer.postings = append(offer.postings, posting)
	}
	return offer, nil
}

func (o *MarineOffer) Postings() []MarinePosting { return slices.Clone(o.postings) }

// Evaporation exposes only opening-storage receipts; it is not a land or wet
// stock commit. Later local inflows or marine acknowledgments cannot change it.
func (o *MarineOffer) Evaporation() []EvaporationReceipt { return slices.Clone(o.result.Evaporation) }

// Resolve requires the final wet acknowledgments, not a preflight preview.
// Missing, replayed, or altered acknowledgments invalidate the whole result;
// explicit rejection instead restores the exact liquid parcel to its source.
// The native host must enforce cut freshness at publication; retrying against
// the same immutable cut is deterministic and never mutates either stock.
func (o *MarineOffer) Resolve(cut string, acks []MarineAck) (SpillResult, error) {
	if o == nil || cut == "" || cut != o.cut || len(acks) != len(o.postings) {
		return SpillResult{}, fmt.Errorf("runoff: stale cut or incomplete wet acknowledgments")
	}
	byID := make(map[string]MarineAck, len(acks))
	for _, ack := range acks {
		if _, duplicate := byID[ack.ReceiptID]; duplicate || ack.ReceiptID == "" {
			return SpillResult{}, fmt.Errorf("runoff: duplicate or empty wet acknowledgment identity")
		}
		byID[ack.ReceiptID] = ack
	}
	for _, posting := range o.postings {
		if byID[posting.ReceiptID].MarinePosting != posting {
			return SpillResult{}, fmt.Errorf("runoff: wet acknowledgment changed or did not echo %s", posting.ReceiptID)
		}
	}
	result := SpillResult{Storage: slices.Clone(o.result.Storage), Evaporation: slices.Clone(o.result.Evaporation),
		HeldLiquid: slices.Clone(o.result.HeldLiquid)}
	for i, transfer := range o.result.Transfers {
		posting, marine := o.byTransfer[i]
		ack := byID[posting.ReceiptID]
		if !marine || ack.Accepted {
			result.Transfers = append(result.Transfers, transfer)
			continue
		}
		storage := o.index[transfer.FromSurfaceID]
		var err error
		result.Storage[storage], err = addLiquid(result.Storage[storage], transfer.Parcel)
		if err != nil {
			return SpillResult{}, err
		}
		result.HeldLiquid = append(result.HeldLiquid, HeldLiquid{NodeID: transfer.FromSurfaceID,
			Kg: transfer.Parcel.Kg, Reason: "wet posting rejected: " + ack.Reason})
	}
	return result, nil
}
