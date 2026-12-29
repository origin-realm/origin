package earth

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type v3DrainageIndex struct {
	sourceSHA, runoffSHA, wetRouteSHA string
	nodes                             []v3DrainageGroups
	classes                           []runoff.DrainageKind
	basins                            []string
	byID                              map[int]int
}

type v3DrainageGroups struct{ class, basin int }

func indexV3StableDrainage(b runoff.RunoffBinding, byID map[int]int, wetRouteSHA string) (*v3DrainageIndex, error) {
	if b.Drainage == nil {
		return nil, nil
	}
	d := &v3DrainageIndex{sourceSHA: b.Drainage.SHA256(), runoffSHA: b.SourceSHA256, wetRouteSHA: wetRouteSHA,
		nodes: make([]v3DrainageGroups, len(b.Graph.Nodes)), byID: byID,
		classes: []runoff.DrainageKind{runoff.DrainageExternal, runoff.DrainageEndorheic, runoff.DrainageUnknown}}
	classIndex := map[runoff.DrainageKind]int{
		runoff.DrainageExternal: 0, runoff.DrainageEndorheic: 1, runoff.DrainageUnknown: 2,
	}
	basinIndex := make(map[string]int)
	for i, n := range b.Graph.Nodes {
		a, ok := b.Drainage.At(n.MeshID)
		if !ok {
			return nil, fmt.Errorf("static drainage observation: no bound class for point %d", n.MeshID)
		}
		class, exists := classIndex[a.Kind]
		if !exists {
			if a.Kind != runoff.DrainageLocalMarineClosed {
				return nil, fmt.Errorf("static drainage observation: unsupported class %q", a.Kind)
			}
			class = len(d.classes)
			classIndex[a.Kind] = class
			d.classes = append(d.classes, a.Kind)
		}
		group := v3DrainageGroups{class: class, basin: -1}
		if a.Kind == runoff.DrainageEndorheic {
			basin, exists := basinIndex[a.DestinationID]
			if !exists {
				basin = len(d.basins)
				basinIndex[a.DestinationID] = basin
				d.basins = append(d.basins, a.DestinationID)
			}
			group.basin = basin
		}
		d.nodes[i] = group
	}
	return d, nil
}

type v3DrainageObservation struct {
	SourceSHA256        string                                  `json:"source_sha256"`
	RunoffBindingSHA256 string                                  `json:"runoff_binding_sha256"`
	WetRouteSHA256      string                                  `json:"wet_route_sha256"`
	TotalLocalInKg      string                                  `json:"total_local_in_kg"`
	Classes             map[runoff.DrainageKind]v3DrainageDaily `json:"classes"`
	Basins              map[string]v3DrainageBasinDaily         `json:"basins"`
}

type v3DrainageDaily struct {
	OpeningKg                   string `json:"opening_kg"`
	LocalInKg                   string `json:"local_in_kg"`
	TransferInKg                string `json:"transfer_in_kg"`
	TransferOutKg               string `json:"transfer_out_kg"`
	EvaporationKg               string `json:"evaporation_kg"`
	AcceptedOceanKg             string `json:"accepted_ocean_kg"`
	AcceptedLocalMarineClosedKg string `json:"accepted_local_marine_closed_kg"`
	ClosingKg                   string `json:"closing_kg"`
	EvaporationRequestedKg      string `json:"evaporation_requested_kg"`
	EvaporationUnmetKg          string `json:"evaporation_unmet_kg"`
	EvaporationCoolingJ         string `json:"evaporation_cooling_j"`
	EvaporationCoolingGrantJ    string `json:"evaporation_cooling_grant_j"`
}

type v3DrainageBasinDaily struct {
	v3DrainageDaily
	// A singleton amount is not a measured pond area or an area-volume law.
	WaterAreaM2 *int64 `json:"water_area_m2"`
}

const (
	flowOpen = iota
	flowLocal
	flowEvap
	flowSea
	flowLocalSea
	flowClose
	flowRequest
	flowUnmet
	flowCool
	flowGrant
	flowCount
)

type v3DrainageTotals [flowCount]big.Int

// Request partitioning issues quotes even at nodes that cannot evaporate.
// Such a fully unmet quote does not move water or heat.
func v3UnpaidRunoffQuote(e runoff.EvaporationReceipt) bool {
	return e.RequestedKg >= 0 && e.UnmetKg == e.RequestedKg && e.LiquidParcel == (runoff.Liquid{}) &&
		e.CoolingSpentJ == (model.WideJ{}) && e.VaporEnthalpyJ == (model.WideJ{})
}

func (a *v3DrainageTotals) daily() (v3DrainageDaily, error) {
	var close, paid big.Int
	close.Add(&a[flowOpen], &a[flowLocal]).Sub(&close, &a[flowEvap]).Sub(&close, &a[flowSea]).Sub(&close, &a[flowLocalSea])
	paid.Sub(&a[flowRequest], &a[flowUnmet])
	if close.Cmp(&a[flowClose]) != 0 || paid.Cmp(&a[flowEvap]) != 0 || a[flowCool].Cmp(&a[flowGrant]) > 0 {
		return v3DrainageDaily{}, fmt.Errorf("static drainage observation: stock, payment or heat grant does not close")
	}
	return v3DrainageDaily{
		OpeningKg: a[flowOpen].String(), LocalInKg: a[flowLocal].String(), TransferInKg: "0", TransferOutKg: "0",
		EvaporationKg: a[flowEvap].String(), AcceptedOceanKg: a[flowSea].String(),
		AcceptedLocalMarineClosedKg: a[flowLocalSea].String(), ClosingKg: a[flowClose].String(),
		EvaporationRequestedKg: a[flowRequest].String(), EvaporationUnmetKg: a[flowUnmet].String(),
		EvaporationCoolingJ: a[flowCool].String(), EvaporationCoolingGrantJ: a[flowGrant].String(),
	}, nil
}

func (d *v3DrainageIndex) observe(before, after v3.State, t v3.Trace, wet []wetstep.Support) (*v3DrainageObservation, error) {
	n := len(d.nodes)
	if before.RunoffSHA256 != d.runoffSHA || after.RunoffSHA256 != d.runoffSHA ||
		before.Wet.RouteSHA256 != d.wetRouteSHA || after.Wet.RouteSHA256 != d.wetRouteSHA ||
		len(before.Runoff) != n || len(after.Runoff) != n || len(t.Plan.RunoffIn) != n || len(t.Prepared.RunoffDemand) != n {
		return nil, fmt.Errorf("static drainage observation: incomplete bound daily trace")
	}
	classes, basins := make([]v3DrainageTotals, len(d.classes)), make([]v3DrainageTotals, len(d.basins))
	var word, allInput big.Int
	add := func(g v3DrainageGroups, item int, value *big.Int) {
		if value.Sign() == 0 {
			return
		}
		classes[g.class][item].Add(&classes[g.class][item], value)
		if g.basin >= 0 {
			basins[g.basin][item].Add(&basins[g.basin][item], value)
		}
	}
	for i, group := range d.nodes {
		add(group, flowOpen, word.SetInt64(before.Runoff[i].Kg))
		add(group, flowLocal, word.SetInt64(t.Plan.RunoffIn[i].Kg))
		add(group, flowClose, word.SetInt64(after.Runoff[i].Kg))
	}
	accepted := make(map[int]wetstep.Posting)
	for _, ack := range t.Wet.Postings {
		if ack.Accepted && (ack.Kind == wetstep.Runoff || ack.Kind == wetstep.ShelfDrain) {
			if _, exists := accepted[ack.SourceSurfaceID]; exists {
				return nil, fmt.Errorf("static drainage observation: repeated wet credit at source %d", ack.SourceSurfaceID)
			}
			accepted[ack.SourceSurfaceID] = ack.Posting
		}
	}
	for _, transfer := range t.Runoff.Transfers {
		i, ok := d.byID[transfer.FromSurfaceID]
		if !ok || transfer.Parcel.Kg <= 0 {
			return nil, fmt.Errorf("static drainage observation: invalid paid source %d", transfer.FromSurfaceID)
		}
		src := d.nodes[i]
		switch transfer.To.Kind {
		case runoff.SurfaceReceiver:
			// The validated manifest propagates a single destination along
			// every land edge. Reject a substituted cross-group receipt.
			j, ok := d.byID[transfer.To.NodeID]
			if !ok || src != d.nodes[j] {
				return nil, fmt.Errorf("static drainage observation: paid transfer crossed its bound destination class or basin")
			}
		case runoff.MarineReceiver:
			ack, ok := accepted[transfer.FromSurfaceID]
			node := transfer.To.NodeID
			if !ok || ack.Node != node || node < 0 || node >= len(wet) || ack.LiquidKg != transfer.Parcel.Kg ||
				ack.LiquidSensibleJ != transfer.Parcel.SensibleJ || wet[node].SourceBasin != transfer.To.BasinID {
				return nil, fmt.Errorf("static drainage observation: terrain debit has no matching wet water and heat credit")
			}
			kg := word.SetInt64(transfer.Parcel.Kg)
			switch {
			case !ack.LocalRunoffOnly && wet[node].Class == wetstep.CertifiedOpen && d.classes[src.class] == runoff.DrainageExternal:
				add(src, flowSea, kg)
			case ack.LocalRunoffOnly && wet[node].Class == wetstep.UnknownClosed && d.classes[src.class] == runoff.DrainageLocalMarineClosed && ack.Kind == wetstep.Runoff:
				add(src, flowLocalSea, kg)
			default:
				return nil, fmt.Errorf("static drainage observation: mismatched class or unauthorized wet destination")
			}
			delete(accepted, transfer.FromSurfaceID)
		default:
			return nil, fmt.Errorf("static drainage observation: unrecognized paid receiver")
		}
	}
	if len(accepted) != 0 {
		return nil, fmt.Errorf("static drainage observation: wet credits without corresponding terrain debits")
	}
	for _, e := range t.RunoffOpeningEvap {
		i, ok := d.byID[e.NodeID]
		if !ok || e.RequestedKg < 0 || e.UnmetKg < 0 || e.LiquidParcel.Kg < 0 {
			return nil, fmt.Errorf("static drainage observation: invalid opening evaporation receipt")
		}
		group := d.nodes[i]
		kind := d.classes[group.class]
		demand := t.Prepared.RunoffDemand[i]
		spent, grant := e.CoolingSpentJ.BigInt(), demand.CoolingGrantJ.BigInt()
		if e.RequestedKg != demand.RequestedKg || e.RequestedKg-e.UnmetKg != e.LiquidParcel.Kg ||
			spent.Sign() < 0 || spent.Cmp(grant) > 0 {
			return nil, fmt.Errorf("static drainage observation: evaporation has no matching source demand and heat cap")
		}
		if kind != runoff.DrainageEndorheic && kind != runoff.DrainageUnknown {
			if !v3UnpaidRunoffQuote(e) {
				return nil, fmt.Errorf("static drainage observation: evaporation assigned to a marine destination")
			}
			continue
		}
		add(group, flowEvap, word.SetInt64(e.LiquidParcel.Kg))
		add(group, flowRequest, word.SetInt64(e.RequestedKg))
		add(group, flowUnmet, word.SetInt64(e.UnmetKg))
		add(group, flowCool, spent)
		add(group, flowGrant, grant)
	}
	out := &v3DrainageObservation{SourceSHA256: d.sourceSHA, RunoffBindingSHA256: after.RunoffSHA256, WetRouteSHA256: after.Wet.RouteSHA256,
		Classes: make(map[runoff.DrainageKind]v3DrainageDaily, len(classes)),
		Basins:  make(map[string]v3DrainageBasinDaily, len(basins))}
	for i, name := range d.classes {
		row, err := classes[i].daily()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out.Classes[name] = row
		allInput.Add(&allInput, &classes[i][flowLocal])
	}
	out.TotalLocalInKg = allInput.String()
	for i, name := range d.basins {
		row, err := basins[i].daily()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out.Basins[name] = v3DrainageBasinDaily{v3DrainageDaily: row}
	}
	return out, nil
}
