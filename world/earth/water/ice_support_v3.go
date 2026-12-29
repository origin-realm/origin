package water

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
)

type IceSupportKind uint8

const (
	GroundedIceSupport IceSupportKind = iota + 1
	ShelfIceSupport
)

// IceSupport is deferred freshwater ice on one disjoint same-class raw
// component within one model cell and one exact wet landing catchment. Its ID
// is the first raw point of that support, not the model-cell ID. A target is nil if no proved route
// exists. Shelf and grounded ice never loan components to one another.
type IceSupport struct {
	ID, Cell, Component int
	Kind                IceSupportKind
	AreaM2              int64
	SourcePoints        int
	Calving             *IceSupportCoast
}

// IceSupportCoast proves static geometric access to a specific open wet node.
// The D4 path on the fixed ice mask and the wet-node exit do not prove actual
// flow direction, travel time, dynamic ice extent, or under-shelf exchange.
type IceSupportCoast struct {
	WetNodeID, BasinID           int
	ShoreIcePoint, ShoreWetPoint int
	D4IceSteps                   int
	SupportEvidenceID            string
}

type IceSupportsV3 struct {
	SourceSHA256, CoastSHA256, SupportSHA256 string
	Supports                                 []IceSupport
	RawSupportID                             []int32 // -1 outside a positive-area fixed ice support
}

func LoadIceSupportsV3(coastDir, supportDir string, grid model.Grid) (IceSupportsV3, error) {
	source, coreSHA, supportSHA, err := loadCalvingTopology(coastDir, supportDir, grid)
	if err != nil {
		return IceSupportsV3{}, err
	}
	bound, err := BuildIceSupportsV3(source, grid)
	if err != nil {
		return IceSupportsV3{}, err
	}
	bound.CoastSHA256, bound.SupportSHA256 = coreSHA, supportSHA
	return bound, nil
}

func BuildIceSupportsV3(source CalvingTopology, grid model.Grid) (IceSupportsV3, error) {
	parent, _, _, err := validateCalvingTopology(source, grid)
	if err != nil {
		return IceSupportsV3{}, err
	}
	component, _ := labelCalvingIce(source)
	open := make([]bool, len(source.Nodes))
	for _, face := range source.Faces {
		from, to, err := calvingFaceNodes(source, grid, face)
		if err != nil {
			return IceSupportsV3{}, err
		}
		if face.Active && from.BasinID == to.BasinID {
			open[face.FromNode], open[face.ToNode] = true, true
		}
	}
	coasts, route, distance := nearestIceSupportCoasts(source, open)
	bound := IceSupportsV3{SourceSHA256: source.SourceSHA256, RawSupportID: make([]int32, len(source.Class))}
	type supportKey struct{ cell, component, wetNode int }
	index := make(map[supportKey]int)
	chosen := make([]int, 0)
	steps := make([]int32, 0)
	for raw, comp := range component {
		bound.RawSupportID[raw] = -1
		if comp < 0 || source.IceAreaM2[raw] == 0 {
			continue
		}
		candidate, wetNode := int(route[raw])-1, -1
		if candidate >= 0 {
			wetNode = coasts[candidate].node
		}
		key := supportKey{cell: parent[raw], component: int(comp), wetNode: wetNode}
		i, exists := index[key]
		if !exists {
			i = len(bound.Supports)
			index[key] = i
			kind := GroundedIceSupport
			if source.Class[raw] == 2 {
				kind = ShelfIceSupport
			}
			bound.Supports = append(bound.Supports, IceSupport{ID: raw, Cell: key.cell, Component: key.component, Kind: kind})
			chosen = append(chosen, -1)
			steps = append(steps, 0)
		}
		support := &bound.Supports[i]
		bound.RawSupportID[raw] = int32(support.ID)
		support.AreaM2 += source.IceAreaM2[raw]
		support.SourcePoints++
		if candidate >= 0 && (chosen[i] < 0 || distance[raw] < steps[i] ||
			(distance[raw] == steps[i] && candidate < chosen[i])) {
			chosen[i], steps[i] = candidate, distance[raw]
		}
	}
	for i, candidate := range chosen {
		if candidate < 0 {
			continue
		}
		landfall := coasts[candidate]
		support := &bound.Supports[i]
		support.Calving = &IceSupportCoast{
			WetNodeID: landfall.node, BasinID: int(source.Nodes[landfall.node].BasinID),
			ShoreIcePoint: landfall.ice, ShoreWetPoint: landfall.wet, D4IceSteps: int(steps[i]),
			SupportEvidenceID: fmt.Sprintf("ice-support-v3/%s/%d/%d/%d/%d",
				source.SourceSHA256, support.ID, landfall.ice, landfall.wet, landfall.node),
		}
	}
	return bound, nil
}

type iceLandfall struct{ ice, wet, node int }

func nearestIceSupportCoasts(source CalvingTopology, open []bool) ([]iceLandfall, []int32, []int32) {
	var landfalls []iceLandfall
	for point, kind := range source.Class {
		if (kind != 0 && kind != 2) || source.IceAreaM2[point] == 0 {
			continue
		}
		for _, neighbor := range calvingNeighbors(point, source.Rows, source.Cols) {
			if neighbor >= 0 && source.Class[neighbor] == 3 && source.WetAreaM2[neighbor] > 0 && open[source.WetNode[neighbor]] {
				landfalls = append(landfalls, iceLandfall{ice: point, wet: neighbor, node: int(source.WetNode[neighbor])})
			}
		}
	}
	// At equal dependency length prefer the larger exact wet node, then its
	// stable index and the raw shore IDs. This is a declared geometric choice,
	// never an inferred glacier velocity or a merger of receiving wet nodes.
	slices.SortFunc(landfalls, func(a, b iceLandfall) int {
		if sizes := cmp.Compare(source.Nodes[b.node].AreaM2, source.Nodes[a.node].AreaM2); sizes != 0 {
			return sizes
		}
		if nodes := cmp.Compare(a.node, b.node); nodes != 0 {
			return nodes
		}
		if ice := cmp.Compare(a.ice, b.ice); ice != 0 {
			return ice
		}
		return cmp.Compare(a.wet, b.wet)
	})
	route, distance := make([]int32, len(source.Class)), make([]int32, len(source.Class))
	queue := make([]int, 0, len(landfalls))
	for i, landfall := range landfalls {
		if route[landfall.ice] == 0 {
			route[landfall.ice] = int32(i) + 1
			queue = append(queue, landfall.ice)
		}
	}
	for head := 0; head < len(queue); head++ {
		point := queue[head]
		for _, next := range calvingNeighbors(point, source.Rows, source.Cols) {
			if next < 0 || source.Class[next] != source.Class[point] || source.IceAreaM2[next] == 0 || route[next] != 0 {
				continue
			}
			route[next], distance[next] = route[point], distance[point]+1
			queue = append(queue, next)
		}
	}
	return landfalls, route, distance
}
