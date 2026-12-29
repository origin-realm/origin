package earth

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type v3D4Retention struct {
	TerrainStoredKg             string         `json:"terrain_stored_kg"`
	AtTerminalKg                string         `json:"at_unproved_terminal_kg"`
	AtAnyNodeDrainingToTerminal string         `json:"on_paths_to_unproved_terminal_kg"`
	ReturnedToCertifiedWaterKg  string         `json:"returned_to_certified_open_kg"`
	LargestTerminalCatchment    *v3D4Holding   `json:"largest_terminal_catchment,omitempty"`
	Movement                    *v3HeadLedger  `json:"water_head_flow,omitempty"`
	Pond                        *v3PondPayment `json:"terminal_evaporation,omitempty"`
}

type v3PondPayment struct {
	Nodes    int    `json:"paid_nodes"`
	Kg       string `json:"actual_kg"`
	LiquidJ  string `json:"withdrawn_sensible_j"`
	CoolingJ string `json:"spent_cooling_j"`
	VaporJ   string `json:"vapor_enthalpy_j"`
}

func v3PondPayments(evap []runoff.EvaporationReceipt) (*v3PondPayment, error) {
	var kg, sensible, cooling, vapor big.Int
	n := 0
	for _, e := range evap {
		if e.LiquidParcel.Kg == 0 {
			continue
		}
		if e.LiquidParcel.Kg < 0 || e.RequestedKg-e.UnmetKg != e.LiquidParcel.Kg {
			return nil, fmt.Errorf("D4 diagnostic: wrong paid evaporation at point %d", e.NodeID)
		}
		n++
		kg.Add(&kg, big.NewInt(e.LiquidParcel.Kg))
		sensible.Add(&sensible, e.LiquidParcel.SensibleJ.BigInt())
		cooling.Add(&cooling, e.CoolingSpentJ.BigInt())
		vapor.Add(&vapor, e.VaporEnthalpyJ.BigInt())
	}
	if new(big.Int).Add(&sensible, &cooling).Cmp(&vapor) != 0 || new(big.Int).Mul(&kg, big.NewInt(model.VaporizationJPerKg)).Cmp(&vapor) != 0 {
		return nil, fmt.Errorf("D4 diagnostic: actual pond sensible + cooling do not equal vapor enthalpy")
	}
	return &v3PondPayment{n, kg.String(), sensible.String(), cooling.String(), vapor.String()}, nil
}

type v3D4Holding struct {
	TerminalNodeID int    `json:"terminal_node_id"`
	RawPointID     int    `json:"raw_point_id"`
	ParentCell     int    `json:"parent_cell"`
	AllCatchmentKg string `json:"all_catchment_kg"`
	AtTerminalKg   int64  `json:"at_terminal_kg"`
}

// A D4 catchment means the source points whose single proved land route
// ends at the same terminal. It is not a fill/spill depression, a lake
// capacity, or evidence of how soon material could enter the terminal.
type v3D4Point struct{ ID, MeshID, Cell int }

type v3D4RetentionIndex struct {
	topology string
	nodes    []v3D4Point
	terminal []int
	byID     map[int]int
}

func indexV3D4Retention(binding runoff.RunoffBinding) (*v3D4RetentionIndex, error) {
	nodes := binding.Graph.Nodes
	if binding.SourceSHA256 == "" || len(nodes) == 0 {
		return nil, fmt.Errorf("D4 diagnostic: true terrain source not bound")
	}
	byID := make(map[int]int, len(nodes))
	terminal := make([]int, len(nodes))
	const unseen = -2
	const visiting = -3
	for i, node := range nodes {
		if _, duplicate := byID[node.ID]; duplicate || node.ID < 0 || len(node.Members) == 0 {
			return nil, fmt.Errorf("D4 diagnostic: invalid original terrain source %d", node.ID)
		}
		byID[node.ID] = i
		terminal[i] = unseen
	}

	// Resolve each immutable node once. Explicit iteration avoids recursion
	// proportional to the path length on the original 10-minute terrain.
	var path []int
	for start := range nodes {
		if terminal[start] != unseen {
			continue
		}
		path = path[:0]
		index := start
		outlet := -1 // proved path ends at the certified sea boundary
		for {
			status := terminal[index]
			if status == visiting {
				return nil, fmt.Errorf("D4 diagnostic: cycle at original node %d", nodes[index].ID)
			}
			if status != unseen {
				outlet = status
				break
			}
			terminal[index] = visiting
			path = append(path, index)
			next := nodes[index].Next
			if next == nil {
				outlet = index
				break
			}
			if next.Kind == runoff.MarineReceiver {
				if next.NodeID < 0 || next.BasinID < 0 {
					return nil, fmt.Errorf("D4 diagnostic: no identified marine route for %d", nodes[index].ID)
				}
				break
			}
			n, ok := byID[next.NodeID]
			if next.Kind != runoff.SurfaceReceiver || !ok {
				return nil, fmt.Errorf("D4 diagnostic: no identified terrain route for %d", nodes[index].ID)
			}
			index = n
		}
		for _, node := range path {
			terminal[node] = outlet
		}
	}
	points := make([]v3D4Point, len(nodes))
	for i, node := range nodes {
		points[i] = v3D4Point{node.ID, node.MeshID, node.Members[0].CellID}
	}
	if !binding.WaterSurfaceHead && binding.Drainage == nil {
		byID = nil
	}
	return &v3D4RetentionIndex{binding.SourceSHA256, points, terminal, byID}, nil
}

// Only call on the commit candidate checked by the independent terrain/wet
// audits. This observer reads the unique authoritative stock and exact accepted
// typed shoreline posts; it never returns a parcel and never mutates the day.
func (idx *v3D4RetentionIndex) read(state v3.State, wetReceipts []wetstep.PostingReceipt) (v3D4Retention, error) {
	var out v3D4Retention
	if state.RunoffSHA256 != idx.topology || len(state.Runoff) != len(idx.nodes) {
		return out, fmt.Errorf("D4 diagnostic: actual state uses another terrain source")
	}
	var all, still, atTerminal, returned big.Int
	byTerminal := make(map[int]*big.Int)
	var kilogram big.Int
	for i, stock := range state.Runoff {
		if stock.Kg < 0 {
			return out, fmt.Errorf("D4 diagnostic: negative stock at %d", idx.nodes[i].ID)
		}
		if stock.Kg == 0 {
			continue
		}
		kilogram.SetInt64(stock.Kg)
		all.Add(&all, &kilogram)
		terminal := idx.terminal[i]
		if terminal < 0 {
			continue
		}
		still.Add(&still, &kilogram)
		if terminal == i {
			atTerminal.Add(&atTerminal, &kilogram)
		}
		if byTerminal[terminal] == nil {
			byTerminal[terminal] = new(big.Int)
		}
		byTerminal[terminal].Add(byTerminal[terminal], &kilogram)
	}

	largest := -1
	var peak big.Int
	for i, mass := range byTerminal {
		comparison := mass.Cmp(&peak)
		if largest == -1 || comparison > 0 || comparison == 0 && idx.nodes[i].ID < idx.nodes[largest].ID {
			largest = i
			peak.Set(mass)
		}
	}
	if largest >= 0 {
		node := idx.nodes[largest]
		out.LargestTerminalCatchment = &v3D4Holding{
			TerminalNodeID: node.ID,
			RawPointID:     node.MeshID,
			ParentCell:     node.Cell,
			AllCatchmentKg: peak.String(),
			AtTerminalKg:   state.Runoff[largest].Kg,
		}
	}

	for _, ack := range wetReceipts {
		if !ack.Accepted || ack.LocalRunoffOnly || (ack.Kind != wetstep.Runoff && ack.Kind != wetstep.ShelfDrain) {
			continue
		}
		if ack.LiquidKg <= 0 {
			return v3D4Retention{}, fmt.Errorf("D4 diagnostic: accepted shoreline receipt has no liquid")
		}
		returned.Add(&returned, kilogram.SetInt64(ack.LiquidKg))
	}
	out.TerrainStoredKg, out.AtTerminalKg = all.String(), atTerminal.String()
	out.AtAnyNodeDrainingToTerminal, out.ReturnedToCertifiedWaterKg = still.String(), returned.String()
	return out, nil
}

// For head routing, "unproved" always denotes the *original* immutable
// catchment membership, never a class updated to make a stock disappear.
// Crossing an old divide is distinct from an acknowledged delivery at sea.
type v3HeadLedger struct {
	LocalKg         string `json:"local_in_kg"`
	TrappedLocalKg  string `json:"local_into_original_unproved_kg"`
	TowardCoastKg   string `json:"unproved_to_proved_path_kg"`
	AwayFromCoastKg string `json:"proved_to_unproved_path_kg"`
	OutOfTerminalKg string `json:"from_original_terminal_kg"`
	ToSeaKg         string `json:"accepted_shore_kg"`
}

func (idx *v3D4RetentionIndex) headLedger(day v3.Trace, accepted string) (*v3HeadLedger, error) {
	if len(day.Plan.RunoffIn) != len(idx.nodes) || len(idx.byID) != len(idx.nodes) {
		return nil, fmt.Errorf("D4 diagnostic: incomplete original membership")
	}
	var local, held, away, toward, drained, sea, term big.Int
	for i, p := range day.Plan.RunoffIn {
		if p.Kg < 0 {
			return nil, fmt.Errorf("D4 diagnostic: negative local input")
		}
		if p.Kg == 0 {
			continue
		}
		local.Add(&local, term.SetInt64(p.Kg))
		if idx.terminal[i] >= 0 {
			held.Add(&held, &term)
		}
	}
	for _, x := range day.Runoff.Transfers {
		i, ok := idx.byID[x.FromSurfaceID]
		if !ok || x.Parcel.Kg <= 0 {
			return nil, fmt.Errorf("D4 diagnostic: unbound transfer source or missing kg")
		}
		term.SetInt64(x.Parcel.Kg)
		if x.To.Kind == runoff.MarineReceiver {
			if idx.terminal[i] >= 0 {
				return nil, fmt.Errorf("D4 diagnostic: unproved source acquired a marine exit")
			}
			sea.Add(&sea, &term)
			continue
		}
		j, ok := idx.byID[x.To.NodeID]
		if !ok || x.To.Kind != runoff.SurfaceReceiver {
			return nil, fmt.Errorf("D4 diagnostic: transfer off the bound source")
		}
		if idx.terminal[i] == i {
			drained.Add(&drained, &term)
		}
		if idx.terminal[i] >= 0 && idx.terminal[j] < 0 {
			toward.Add(&toward, &term)
		}
		if idx.terminal[i] < 0 && idx.terminal[j] >= 0 {
			away.Add(&away, &term)
		}
	}
	if sea.String() != accepted {
		return nil, fmt.Errorf("D4 diagnostic: transfer and accepted sea mass disagree")
	}
	return &v3HeadLedger{local.String(), held.String(), toward.String(), away.String(), drained.String(), sea.String()}, nil
}
