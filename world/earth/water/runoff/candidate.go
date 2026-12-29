package runoff

import (
	"container/heap"
	"fmt"
	"math/big"
	"slices"
)

type SpillBoundaryEvidence struct {
	InsideID, OutsideID int
	OutsideKnown        bool
	SameLayer           bool
	OutsideElevationMM  int64
}

type SpillGateCandidate struct {
	SaddlePointID, OutsidePointID int
	Marine                        *MarineOutlet
}

// SpillCandidate is a read-only geometric result, never an approval or an
// instruction to change the graph. LocalSillProved and MarineChainProved are
// deliberately separate: a proved local sill may empty into another closed
// basin. Same-height plateau gates and unknown boundaries remain candidates.
type SpillCandidate struct {
	SourceSHA256                       string
	SeedPointID                        int
	SeedElevationMM, SpillMM           int64
	SpillKnown                         bool
	Status                             string
	MinimaxPath                        []int
	Footprint                          []TerrainPoint
	Boundary                           []SpillBoundaryEvidence
	PlateauPointIDs, UnknownPointIDs   []int
	Gates                              []SpillGateCandidate
	LocalSillProved, MarineChainProved bool
	LocalProof                         *ProvenSaddle
	CapacityKg                         *big.Int
	Downstream                         []RunoffExit
	MarineReceiver                     *Receiver
	ChainStop                          string
}

// FindSpillCandidate queries the original source mesh without filling,
// excavating or rewiring it. Minimax search obtains only a prospective spill
// height. Certification separately expands EVERY same-layer point reachable
// from the seed with z < spill, and examines every boundary face at that height.
// Raw-point ordering resolves computational search ties, never physical
// equal-height outlet multiplicity. No result is automatically host-enabled.
func FindSpillCandidate(binding RunoffBinding, seedRawID int) (SpillCandidate, error) {
	view := spillTerrainView{graph: binding.Graph}
	result := SpillCandidate{SourceSHA256: binding.SourceSHA256, SeedPointID: seedRawID}
	if view.graph.Rows <= 0 || view.graph.Cols < 2 ||
		!slices.IsSortedFunc(view.graph.Nodes, func(a, b RunoffNode) int { return compareSpillID(a.ID, b.ID) }) {
		return result, fmt.Errorf("runoff: candidate requires the checked source graph")
	}
	seed, exists := view.point(seedRawID)
	if !exists {
		return result, fmt.Errorf("runoff: candidate seed lacks source support")
	}
	result.SeedElevationMM = seed.ElevationMM
	if !canRouteRunoff(seed) {
		result.Status = "seed_has_unknown_surface_or_elevation"
		return result, nil
	}
	marineBySource := make(map[int][]MarineOutlet)
	for _, outlet := range binding.MarineOutlets {
		point, exists := view.point(outlet.FromID)
		if !exists {
			return result, fmt.Errorf("runoff: candidate shoreline lacks its source point")
		}
		valid, err := proveRunoffMarine(view.graph.Rows, view.graph.Cols, point, outlet)
		if err != nil {
			return result, err
		}
		if valid {
			marineBySource[outlet.FromID] = append(marineBySource[outlet.FromID], outlet)
		}
	}
	path, level, found := minimaxSpillPath(view, seed, marineBySource)
	if !found {
		result.Status = "no_known_lower_receiver"
		return result, nil
	}
	result.SpillKnown, result.SpillMM, result.MinimaxPath = true, level, path
	if level <= seed.ElevationMM {
		result.Status = "not_a_retaining_depression"
		return result, nil
	}
	proofPoints, members := expandSpillFootprint(view, seed, level)
	result.Footprint = make([]TerrainPoint, 0, len(members))
	for id := range members {
		result.Footprint = append(result.Footprint, proofPoints[id])
	}
	slices.SortFunc(result.Footprint, func(a, b TerrainPoint) int { return compareSpillID(a.ID, b.ID) })
	unknown := make(map[int]bool)
	plateauStarts := make(map[int]bool)
	for _, point := range result.Footprint {
		for _, rawID := range runoffNeighbors(point.ID, view.graph.Rows, view.graph.Cols) {
			if rawID < 0 || members[rawID] {
				continue
			}
			outside, exists := view.point(rawID)
			evidence := SpillBoundaryEvidence{InsideID: point.ID, OutsideID: rawID,
				OutsideKnown: exists && canRouteRunoff(outside)}
			if evidence.OutsideKnown {
				evidence.SameLayer = sameRunoffLayer(seed.Surface, outside.Surface)
				evidence.OutsideElevationMM = outside.ElevationMM
				proofPoints[rawID] = outside
			}
			result.Boundary = append(result.Boundary, evidence)
			if !evidence.OutsideKnown || !evidence.SameLayer {
				unknown[rawID] = true
			} else if outside.ElevationMM == level {
				plateauStarts[rawID] = true
			}
		}
	}
	result.PlateauPointIDs, result.Gates = spillPlateauGates(view, seed.Surface, level, members,
		plateauStarts, proofPoints, unknown, marineBySource)
	for id := range unknown {
		result.UnknownPointIDs = append(result.UnknownPointIDs, id)
	}
	slices.Sort(result.UnknownPointIDs)
	// A known candidate branch can have a completely proved marine chain
	// even when an additional unknown boundary prevents certification of
	// the basin/outlet as a whole. Do not conflate the two proof predicates.
	if len(result.PlateauPointIDs) == 1 && len(result.Gates) == 1 {
		gate := result.Gates[0]
		if gate.Marine != nil {
			receiver := Receiver{Kind: MarineReceiver, NodeID: gate.Marine.WetNodeID, BasinID: gate.Marine.BasinID}
			result.MarineChainProved, result.MarineReceiver = true, &receiver
			result.ChainStop = "proved_marine_face"
		} else {
			result.Downstream, result.MarineReceiver, result.ChainStop = traceSpillMarineChain(view,
				gate.OutsidePointID, level, members, marineBySource)
			result.MarineChainProved = result.MarineReceiver != nil
		}
	}
	switch {
	case len(result.UnknownPointIDs) != 0:
		result.Status = "unknown_or_cross_layer_boundary"
		return result, nil
	case len(result.PlateauPointIDs) != 1:
		result.Status = "equal_height_saddle_plateau"
		return result, nil
	case len(result.Gates) != 1:
		result.Status = "multiple_or_unproved_equal_spill_faces"
		return result, nil
	}
	gate := result.Gates[0]
	ids := make([]int, len(result.Footprint))
	for i, point := range result.Footprint {
		ids[i] = point.ID
	}
	proof := ProvenSaddle{ID: seed.ID, BasinPointIDs: ids, SaddlePointID: gate.SaddlePointID,
		ReceiverPointID: gate.OutsidePointID, SpillMM: level, Marine: gate.Marine}
	depression, err := proveRunoffDepression(view.graph.Rows, view.graph.Cols, proofPoints, proof)
	if err != nil {
		result.Status = "local_sill_certificate_failed"
		return result, nil
	}
	result.LocalSillProved, result.LocalProof, result.CapacityKg = true, &proof, new(big.Int).Set(depression.CapacityKg)
	result.Status = "local_sill_proved"
	if result.MarineChainProved {
		result.Status = "local_sill_and_marine_chain_proved"
	}
	return result, nil
}

type spillTerrainView struct{ graph RunoffGraph }

func (view spillTerrainView) node(id int) (RunoffNode, bool) {
	nodeID, exists := view.graph.PointNode[id]
	if !exists {
		return RunoffNode{}, false
	}
	index, exists := slices.BinarySearchFunc(view.graph.Nodes, nodeID, func(node RunoffNode, target int) int {
		return compareSpillID(node.ID, target)
	})
	if !exists {
		return RunoffNode{}, false
	}
	return view.graph.Nodes[index], true
}

func (view spillTerrainView) point(id int) (TerrainPoint, bool) {
	node, exists := view.node(id)
	if exists {
		for _, point := range node.Members {
			if point.ID == id {
				return point, true
			}
		}
	}
	return TerrainPoint{}, false
}

type spillSearchItem struct {
	id, steps int
	level     int64
}
type spillSearchHeap []spillSearchItem

func (items spillSearchHeap) Len() int { return len(items) }
func (items spillSearchHeap) Less(i, j int) bool {
	a, b := items[i], items[j]
	if a.level != b.level {
		return a.level < b.level
	}
	if a.steps != b.steps {
		return a.steps < b.steps
	}
	return a.id < b.id
}
func (items spillSearchHeap) Swap(i, j int)   { items[i], items[j] = items[j], items[i] }
func (items *spillSearchHeap) Push(value any) { *items = append(*items, value.(spillSearchItem)) }
func (items *spillSearchHeap) Pop() any {
	last := (*items)[len(*items)-1]
	*items = (*items)[:len(*items)-1]
	return last
}

func minimaxSpillPath(view spillTerrainView, seed TerrainPoint, marine map[int][]MarineOutlet) ([]int, int64, bool) {
	start := spillSearchItem{id: seed.ID, level: seed.ElevationMM}
	best := map[int]spillSearchItem{seed.ID: start}
	previous := map[int]int{seed.ID: -1}
	queue := &spillSearchHeap{start}
	for queue.Len() != 0 {
		current := heap.Pop(queue).(spillSearchItem)
		if best[current.id] != current {
			continue
		}
		point, _ := view.point(current.id)
		goal := point.ElevationMM < seed.ElevationMM
		for _, outlet := range marine[point.ID] {
			goal = goal || outlet.WaterLevelMM < seed.ElevationMM
		}
		if goal {
			var path []int
			for id := current.id; id >= 0; id = previous[id] {
				path = append(path, id)
			}
			slices.Reverse(path)
			return path, current.level, true
		}
		for _, rawID := range runoffNeighbors(point.ID, view.graph.Rows, view.graph.Cols) {
			neighbor, exists := view.point(rawID)
			if rawID < 0 || !exists || !canRouteRunoff(neighbor) || !sameRunoffLayer(seed.Surface, neighbor.Surface) {
				continue
			}
			candidate := spillSearchItem{id: rawID, steps: current.steps + 1, level: max(current.level, neighbor.ElevationMM)}
			old, exists := best[rawID]
			if !exists || candidate.level < old.level || (candidate.level == old.level && candidate.steps < old.steps) {
				best[rawID], previous[rawID] = candidate, point.ID
				heap.Push(queue, candidate)
			}
		}
	}
	return nil, 0, false
}

func expandSpillFootprint(view spillTerrainView, seed TerrainPoint, level int64) (map[int]TerrainPoint, map[int]bool) {
	points := map[int]TerrainPoint{seed.ID: seed}
	members := map[int]bool{seed.ID: true}
	queue := []int{seed.ID}
	for head := 0; head < len(queue); head++ {
		for _, rawID := range runoffNeighbors(queue[head], view.graph.Rows, view.graph.Cols) {
			point, exists := view.point(rawID)
			if rawID < 0 || !exists || !canRouteRunoff(point) || !sameRunoffLayer(seed.Surface, point.Surface) ||
				point.ElevationMM >= level || members[rawID] {
				continue
			}
			points[rawID], members[rawID] = point, true
			queue = append(queue, rawID)
		}
	}
	return points, members
}

func spillPlateauGates(view spillTerrainView, surface TerrainSurface, level int64, members, starts map[int]bool,
	points map[int]TerrainPoint, unknown map[int]bool, marine map[int][]MarineOutlet) ([]int, []SpillGateCandidate) {
	plateau := make(map[int]bool)
	queue := make([]int, 0, len(starts))
	for id := range starts {
		plateau[id] = true
		queue = append(queue, id)
	}
	slices.Sort(queue)
	var gates []SpillGateCandidate
	for head := 0; head < len(queue); head++ {
		id := queue[head]
		point, _ := view.point(id)
		points[id] = point
		for _, rawID := range runoffNeighbors(id, view.graph.Rows, view.graph.Cols) {
			if rawID < 0 || members[rawID] {
				continue
			}
			outside, exists := view.point(rawID)
			if !exists {
				proved := false
				for _, outlet := range marine[id] {
					if outlet.ToRawID == rawID && outlet.WaterLevelMM < level {
						copy := outlet
						gates = append(gates, SpillGateCandidate{SaddlePointID: id, OutsidePointID: rawID, Marine: &copy})
						proved = true
					}
				}
				if !proved {
					unknown[rawID] = true
				}
				continue
			}
			if !canRouteRunoff(outside) || !sameRunoffLayer(surface, outside.Surface) {
				unknown[rawID] = true
				continue
			}
			points[rawID] = outside
			if outside.ElevationMM < level {
				gates = append(gates, SpillGateCandidate{SaddlePointID: id, OutsidePointID: rawID})
			} else if outside.ElevationMM == level && !plateau[rawID] {
				plateau[rawID] = true
				queue = append(queue, rawID)
			}
		}
	}
	slices.Sort(queue)
	slices.SortFunc(gates, func(a, b SpillGateCandidate) int {
		if a.SaddlePointID != b.SaddlePointID {
			return compareSpillID(a.SaddlePointID, b.SaddlePointID)
		}
		return compareSpillID(a.OutsidePointID, b.OutsidePointID)
	})
	return queue, gates
}

func traceSpillMarineChain(view spillTerrainView, start int, sillMM int64, footprint map[int]bool,
	marine map[int][]MarineOutlet) ([]RunoffExit, *Receiver, string) {
	var chain []RunoffExit
	seen := make(map[int]bool)
	for current := start; ; {
		if footprint[current] || seen[current] {
			return chain, nil, "downstream_returns_to_footprint_or_cycles"
		}
		seen[current] = true
		node, exists := view.node(current)
		point, known := view.point(current)
		if !exists || !known || node.Next == nil || node.Exit == nil || len(node.Members) != 1 || node.Exit.FromMeshID != current {
			return chain, nil, "downstream_held_or_not_an_original_single_support"
		}
		exit := *node.Exit
		if !runoffAdjacent(current, exit.ToMeshID, view.graph.Rows, view.graph.Cols) {
			return chain, nil, "downstream_lacks_original_D4_face"
		}
		if node.Next.Kind == MarineReceiver {
			for _, outlet := range marine[current] {
				if outlet.ToRawID == exit.ToMeshID && outlet.WetNodeID == node.Next.NodeID &&
					outlet.BasinID == node.Next.BasinID && outlet.WaterLevelMM < sillMM &&
					exit.ProvenSegmentMM == outlet.ProvenSegmentMM && exit.ProvenSegmentMM > 0 {
					chain = append(chain, exit)
					receiver := *node.Next
					return chain, &receiver, "proved_marine_face"
				}
			}
			return chain, nil, "marine_face_or_head_not_proved"
		}
		target, known := view.point(exit.ToMeshID)
		if !known || !canRouteRunoff(target) || !sameRunoffLayer(point.Surface, target.Surface) ||
			target.ElevationMM >= point.ElevationMM || view.graph.PointNode[target.ID] != node.Next.NodeID {
			return chain, nil, "downstream_not_a_strict_same_layer_drop"
		}
		chain = append(chain, exit)
		current = target.ID
	}
}

func compareSpillID(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
