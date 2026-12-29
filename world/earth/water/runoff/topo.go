package runoff

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"slices"
)

type TerrainSurface uint8

const (
	UnknownSurface TerrainSurface = iota
	BareLandSurface
	GroundedIceSurface
	ShelfTopSurface
	LakeSurface
	UnknownUnderShelfSurface
)

// TerrainPoint is one source-mesh support, not a coarse-cell water pool.
// ElevationMM describes the actual retaining bed/surface. In particular, a
// known lake surface height is not proof of its unknown bed elevation.
// The caller must bind the datum and source before setting ElevationKnown.
type TerrainPoint struct {
	ID, Row, Col          int
	Surface               TerrainSurface
	AreaM2, ElevationMM   int64
	ElevationKnown        bool
	CellID, HeatReserveID int
	// East, north, west, south source-center distances in integer mm.
	// All zero means an unlocated synthetic mesh with equal unit steps.
	NeighborDistanceMM [4]int64
}

// MarineOutlet is an observed source-mesh shoreline segment. A basin label,
// low elevation, nearby ocean, or unproved under-shelf cavity alone cannot
// create it. ToRawID uses the same raw row-major mesh as FromID.
type MarineOutlet struct {
	FromID, ToRawID                   int
	WetNodeID, BasinID, HeatReserveID int
	ProvenSegmentMM, WaterLevelMM     int64
	LevelKnown, OceanConnected        bool
	DistanceMM                        int64
}

// ProvenSaddle describes a specifically supplied depression and its genuine
// retaining sill. BasinPointIDs contain the connected below-sill supports,
// not the sill itself. SaddlePointID must be an adjacent, measured point at
// SpillMM. ReceiverPointID is a strictly lower neighbor beyond that sill;
// alternatively Marine proves the sill's marine exit. No priority-flood
// excavation, implied channel, unknown boundary, or nearest-sea rule is used.
type ProvenSaddle struct {
	ID, SaddlePointID, ReceiverPointID int
	BasinPointIDs                      []int
	SpillMM                            int64
	Marine                             *MarineOutlet
}

// RunoffExit preserves the raw face supporting one graph step. A spill goes
// basin -> saddle -> downstream in two passes, not a hidden two-face jump.
type RunoffExit struct {
	FromMeshID, ToMeshID              int
	FromSurface, ToSurface            TerrainSurface
	WetNodeID, BasinID, HeatReserveID int
	ProvenSegmentMM                   int64
	DistanceMM                        int64
	IsSaddle                          bool
}

// RunoffNode is an independently identified source-mesh pool. Only an
// explicitly validated depression may join several Members; bare land/ice
// points are never pooled merely because they occupy the same model cell.
// Member heat-reserve identities are retained, not replaced by one invented
// temperature. CapacityKg=nil and Next=nil mean that outflow is not proved.
type RunoffNode struct {
	ID, MeshID     int
	Surface        TerrainSurface
	Members        []TerrainPoint
	CapacityKg     *big.Int
	Next           *Receiver
	Exit           *RunoffExit
	MayEvaporate   bool
	Exposed        bool // geometric exposure; thermal identity may still be unbound
	exitHeadMM     int64
	exitDistanceMM int64
}

type RunoffDepression struct {
	ID, NodeID, SaddlePointID int
	MemberIDs                 []int
	CapacityKg                *big.Int
}

type RunoffGraph struct {
	Rows, Cols          int
	Nodes               []RunoffNode
	PointNode           map[int]int
	Depressions         []RunoffDepression
	MarineReceivers     []Receiver
	UnprovedMarineCount int
}

// Plan makes independent immutable values for the dynamic one-face settlement.
func (graph RunoffGraph) Plan() []SpillPlan {
	plans := make([]SpillPlan, len(graph.Nodes))
	for i, node := range graph.Nodes {
		plans[i] = SpillPlan{NodeID: node.ID, MayEvaporate: node.MayEvaporate}
		if node.CapacityKg != nil {
			plans[i].SpillAtKg = new(big.Int).Set(node.CapacityKg)
		}
		if node.Next != nil {
			receiver := *node.Next
			plans[i].Next = &receiver
		}
	}
	return plans
}

// BuildRunoffGraph selects at most one certified next step per pool. For
// ordinary terrain it chooses the greatest strict D4 slope, then the lowest
// source-mesh receiver point ID. That is a deterministic topology policy, not an
// inferred river velocity or daily travel distance. Flats and closed pits stay.
func BuildRunoffGraph(rows, cols int, points []TerrainPoint, outlets []MarineOutlet, saddles []ProvenSaddle) (RunoffGraph, error) {
	if rows <= 0 || cols < 2 || rows > math.MaxInt/cols {
		return RunoffGraph{}, fmt.Errorf("runoff: invalid source mesh shape")
	}
	points = slices.Clone(points)
	slices.SortFunc(points, func(a, b TerrainPoint) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	pointByID := make(map[int]TerrainPoint, len(points))
	for _, point := range points {
		if point.Row < 0 || point.Row >= rows || point.Col < 0 || point.Col >= cols ||
			point.ID != point.Row*cols+point.Col || point.AreaM2 <= 0 ||
			point.Surface > UnknownUnderShelfSurface {
			return RunoffGraph{}, fmt.Errorf("runoff: invalid terrain point")
		}
		if _, exists := pointByID[point.ID]; exists {
			return RunoffGraph{}, fmt.Errorf("runoff: duplicate terrain point %d", point.ID)
		}
		located := point.NeighborDistanceMM != [4]int64{}
		for direction, neighbor := range runoffNeighbors(point.ID, rows, cols) {
			distance := point.NeighborDistanceMM[direction]
			if distance < 0 || (located && neighbor >= 0 && distance == 0) {
				return RunoffGraph{}, fmt.Errorf("runoff: incomplete or negative source-center distances")
			}
		}
		pointByID[point.ID] = point
	}
	graph := RunoffGraph{Rows: rows, Cols: cols, PointNode: make(map[int]int, len(points))}
	owner := make(map[int]int)
	saddleIDs := make(map[int]bool)
	for _, saddle := range saddles {
		if saddle.ID < 0 || saddleIDs[saddle.ID] {
			return RunoffGraph{}, fmt.Errorf("runoff: duplicate or negative saddle identity")
		}
		saddleIDs[saddle.ID] = true
		depression, err := proveRunoffDepression(rows, cols, pointByID, saddle)
		if err != nil {
			return RunoffGraph{}, err
		}
		for _, id := range depression.MemberIDs {
			if _, exists := owner[id]; exists {
				return RunoffGraph{}, fmt.Errorf("runoff: overlapping proved depressions")
			}
			owner[id] = depression.NodeID
		}
		graph.Depressions = append(graph.Depressions, depression)
	}
	index := make(map[int]int, len(points))
	for _, point := range points {
		id := point.ID
		if joined, ok := owner[id]; ok {
			id = joined
		}
		graph.PointNode[point.ID] = id
		position, exists := index[id]
		if !exists {
			position = len(graph.Nodes)
			index[id] = position
			graph.Nodes = append(graph.Nodes, RunoffNode{ID: id, MeshID: id, Surface: point.Surface})
		}
		node := &graph.Nodes[position]
		node.Members = append(node.Members, point)
		node.Exposed = node.Exposed || exposedRunoffSurface(point.Surface)
		node.MayEvaporate = node.MayEvaporate || (exposedRunoffSurface(point.Surface) && point.HeatReserveID >= 0)
	}
	// Ordinary points route only through a true strict drop. Depression
	// members do not individually leak through their retaining boundary.
	for _, point := range points {
		if _, joined := owner[point.ID]; joined || !canRouteRunoff(point) || point.Surface == LakeSurface {
			continue
		}
		node := &graph.Nodes[index[point.ID]]
		for _, rawID := range runoffNeighbors(point.ID, rows, cols) {
			neighbor, exists := pointByID[rawID]
			if rawID < 0 || !exists || !canRouteRunoff(neighbor) || !sameRunoffLayer(point.Surface, neighbor.Surface) ||
				neighbor.ElevationMM >= point.ElevationMM {
				continue
			}
			receiver := Receiver{Kind: SurfaceReceiver, NodeID: graph.PointNode[rawID]}
			exit := RunoffExit{FromMeshID: point.ID, ToMeshID: rawID, FromSurface: point.Surface,
				ToSurface: neighbor.Surface, WetNodeID: -1, BasinID: -1, HeatReserveID: neighbor.HeatReserveID,
				DistanceMM: runoffStepDistance(point, rawID, rows, cols)}
			chooseRunoffExit(node, receiver, exit, neighbor.ElevationMM)
		}
	}
	marineBySource := make(map[int][]MarineOutlet)
	marineIdentity := make(map[int]Receiver)
	for _, outlet := range outlets {
		point, exists := pointByID[outlet.FromID]
		if !exists {
			return RunoffGraph{}, fmt.Errorf("runoff: shoreline has no terrain source")
		}
		if target, exists := pointByID[outlet.ToRawID]; exists && target.Surface != UnknownSurface {
			return RunoffGraph{}, fmt.Errorf("runoff: marine shoreline contradicts a known terrain/lake support")
		}
		valid, err := proveRunoffMarine(rows, cols, point, outlet)
		if err != nil {
			return RunoffGraph{}, err
		}
		if !valid {
			graph.UnprovedMarineCount++
			continue
		}
		receiver := Receiver{Kind: MarineReceiver, NodeID: outlet.WetNodeID, BasinID: outlet.BasinID}
		if previous, ok := marineIdentity[outlet.WetNodeID]; ok && previous != receiver {
			return RunoffGraph{}, fmt.Errorf("runoff: wet recipient aliases different basins")
		}
		marineIdentity[outlet.WetNodeID] = receiver
		marineBySource[outlet.FromID] = append(marineBySource[outlet.FromID], outlet)
		if _, joined := owner[point.ID]; joined || point.Surface == LakeSurface {
			continue
		}
		exit := RunoffExit{FromMeshID: point.ID, ToMeshID: outlet.ToRawID, FromSurface: point.Surface,
			WetNodeID: outlet.WetNodeID, BasinID: outlet.BasinID, HeatReserveID: outlet.HeatReserveID,
			ProvenSegmentMM: outlet.ProvenSegmentMM, DistanceMM: runoffMarineDistance(point, outlet, rows, cols)}
		chooseRunoffExit(&graph.Nodes[index[point.ID]], receiver, exit, outlet.WaterLevelMM)
	}
	sillOwner := make(map[int]bool)
	for saddleIndex, saddle := range saddles {
		if sillOwner[saddle.SaddlePointID] {
			return RunoffGraph{}, fmt.Errorf("runoff: one sill is assigned contradictory basin passages")
		}
		sillOwner[saddle.SaddlePointID] = true
		if _, joined := owner[saddle.SaddlePointID]; joined {
			return RunoffGraph{}, fmt.Errorf("runoff: saddle belongs to a pooled depression")
		}
		depression := graph.Depressions[saddleIndex]
		basin := &graph.Nodes[index[depression.NodeID]]
		sill := &graph.Nodes[index[saddle.SaddlePointID]]
		near := -1
		for _, member := range depression.MemberIDs {
			if runoffAdjacent(member, saddle.SaddlePointID, rows, cols) && (near < 0 || member < near) {
				near = member
			}
		}
		basin.CapacityKg = new(big.Int).Set(depression.CapacityKg)
		basin.Next = &Receiver{Kind: SurfaceReceiver, NodeID: sill.ID}
		basin.Exit = &RunoffExit{FromMeshID: near, ToMeshID: saddle.SaddlePointID,
			FromSurface: pointByID[near].Surface, ToSurface: pointByID[saddle.SaddlePointID].Surface,
			WetNodeID: -1, BasinID: -1, HeatReserveID: pointByID[saddle.SaddlePointID].HeatReserveID, IsSaddle: true,
			DistanceMM: runoffStepDistance(pointByID[near], saddle.SaddlePointID, rows, cols)}
		sill.CapacityKg = new(big.Int)
		if saddle.Marine != nil {
			outlet := *saddle.Marine
			if !slices.Contains(marineBySource[saddle.SaddlePointID], outlet) {
				return RunoffGraph{}, fmt.Errorf("runoff: saddle's marine exit is not in the proved shoreline table")
			}
			sill.Next = &Receiver{Kind: MarineReceiver, NodeID: outlet.WetNodeID, BasinID: outlet.BasinID}
			sill.Exit = &RunoffExit{FromMeshID: outlet.FromID, ToMeshID: outlet.ToRawID,
				FromSurface: pointByID[outlet.FromID].Surface, WetNodeID: outlet.WetNodeID, BasinID: outlet.BasinID,
				HeatReserveID: outlet.HeatReserveID, ProvenSegmentMM: outlet.ProvenSegmentMM, IsSaddle: true,
				DistanceMM: runoffMarineDistance(pointByID[outlet.FromID], outlet, rows, cols)}
		} else {
			target := pointByID[saddle.ReceiverPointID]
			sill.Next = &Receiver{Kind: SurfaceReceiver, NodeID: graph.PointNode[target.ID]}
			sill.Exit = &RunoffExit{FromMeshID: saddle.SaddlePointID, ToMeshID: target.ID,
				FromSurface: pointByID[saddle.SaddlePointID].Surface, ToSurface: target.Surface,
				WetNodeID: -1, BasinID: -1, HeatReserveID: target.HeatReserveID, IsSaddle: true,
				DistanceMM: runoffStepDistance(pointByID[saddle.SaddlePointID], target.ID, rows, cols)}
		}
	}
	for _, receiver := range marineIdentity {
		graph.MarineReceivers = append(graph.MarineReceivers, receiver)
	}
	slices.SortFunc(graph.MarineReceivers, func(a, b Receiver) int {
		if a.NodeID < b.NodeID {
			return -1
		}
		if a.NodeID > b.NodeID {
			return 1
		}
		return 0
	})
	if _, err := NewSpillEngine(graph.Plan()); err != nil {
		return RunoffGraph{}, err
	}
	return graph, nil
}

func proveRunoffDepression(rows, cols int, points map[int]TerrainPoint, saddle ProvenSaddle) (RunoffDepression, error) {
	members := slices.Clone(saddle.BasinPointIDs)
	slices.Sort(members)
	if len(members) == 0 {
		return RunoffDepression{}, fmt.Errorf("runoff: proved depression has no source support")
	}
	sill, exists := points[saddle.SaddlePointID]
	if !exists || !canRouteRunoff(sill) || sill.ElevationMM != saddle.SpillMM {
		return RunoffDepression{}, fmt.Errorf("runoff: saddle lacks its measured spill elevation")
	}
	memberSet := make(map[int]bool, len(members))
	capacity := new(big.Int)
	for _, id := range members {
		point, exists := points[id]
		if !exists || memberSet[id] || id == sill.ID || !canRouteRunoff(point) ||
			!sameRunoffLayer(point.Surface, sill.Surface) || point.ElevationMM >= saddle.SpillMM {
			return RunoffDepression{}, fmt.Errorf("runoff: invalid below-sill depression support")
		}
		memberSet[id] = true
		// 1 mm over 1 m² is exactly 1 kg in this constant-density water
		// convention. Big integers retain large capacities without clipping.
		depth := new(big.Int).Sub(big.NewInt(saddle.SpillMM), big.NewInt(point.ElevationMM))
		capacity.Add(capacity, depth.Mul(depth, big.NewInt(point.AreaM2)))
	}
	seen := map[int]bool{members[0]: true}
	queue := []int{members[0]}
	touchesSill := false
	for head := 0; head < len(queue); head++ {
		for _, rawID := range runoffNeighbors(queue[head], rows, cols) {
			if rawID < 0 {
				// A physical polar edge has no neighboring support or outflow.
				continue
			}
			if memberSet[rawID] {
				if !seen[rawID] {
					seen[rawID] = true
					queue = append(queue, rawID)
				}
				continue
			}
			if rawID == sill.ID {
				touchesSill = true
			}
			boundary, exists := points[rawID]
			if !exists || !canRouteRunoff(boundary) || !sameRunoffLayer(boundary.Surface, sill.Surface) ||
				boundary.ElevationMM < saddle.SpillMM {
				return RunoffDepression{}, fmt.Errorf("runoff: depression boundary is unknown or below the asserted saddle")
			}
		}
	}
	if len(seen) != len(members) || !touchesSill {
		return RunoffDepression{}, fmt.Errorf("runoff: depression is disconnected from its retaining saddle")
	}
	if saddle.Marine != nil {
		if saddle.Marine.FromID != sill.ID {
			return RunoffDepression{}, fmt.Errorf("runoff: marine saddle source differs from the measured sill")
		}
		valid, err := proveRunoffMarine(rows, cols, sill, *saddle.Marine)
		if err != nil || !valid {
			return RunoffDepression{}, fmt.Errorf("runoff: unproved marine saddle")
		}
	} else {
		receiver, exists := points[saddle.ReceiverPointID]
		if !exists || memberSet[receiver.ID] || !canRouteRunoff(receiver) ||
			!sameRunoffLayer(receiver.Surface, sill.Surface) || receiver.ElevationMM >= saddle.SpillMM ||
			!runoffAdjacent(sill.ID, receiver.ID, rows, cols) {
			return RunoffDepression{}, fmt.Errorf("runoff: saddle has no proved lower downstream face")
		}
	}
	return RunoffDepression{ID: saddle.ID, NodeID: members[0], SaddlePointID: sill.ID,
		MemberIDs: members, CapacityKg: capacity}, nil
}

func proveRunoffMarine(rows, cols int, point TerrainPoint, outlet MarineOutlet) (bool, error) {
	if outlet.FromID != point.ID || outlet.ToRawID < 0 || outlet.ToRawID >= rows*cols ||
		!runoffAdjacent(point.ID, outlet.ToRawID, rows, cols) || outlet.ProvenSegmentMM < 0 || outlet.DistanceMM < 0 {
		return false, fmt.Errorf("runoff: shoreline is not a source-mesh D4 segment")
	}
	if outlet.HeatReserveID < -1 {
		return false, fmt.Errorf("runoff: invalid marine thermal identity")
	}
	if point.NeighborDistanceMM != [4]int64{} && outlet.DistanceMM > 0 &&
		outlet.DistanceMM != runoffStepDistance(point, outlet.ToRawID, rows, cols) {
		return false, fmt.Errorf("runoff: marine distance differs from the source geometry")
	}
	if !canRouteRunoff(point) || outlet.ProvenSegmentMM == 0 || !outlet.LevelKnown ||
		!outlet.OceanConnected || outlet.WetNodeID < 0 || outlet.BasinID < 0 {
		return false, nil
	}
	return point.ElevationMM > outlet.WaterLevelMM, nil
}

func chooseRunoffExit(node *RunoffNode, receiver Receiver, exit RunoffExit, toMM int64) {
	choose := node.Next == nil
	if !choose {
		from := node.Members[0].ElevationMM
		leftHi, leftLo := bits.Mul64(uint64(from)-uint64(toMM), uint64(node.exitDistanceMM))
		rightHi, rightLo := bits.Mul64(uint64(from)-uint64(node.exitHeadMM), uint64(exit.DistanceMM))
		greater := leftHi > rightHi || (leftHi == rightHi && leftLo > rightLo)
		equal := leftHi == rightHi && leftLo == rightLo
		choose = greater || (equal && exit.ToMeshID < node.Exit.ToMeshID)
		if equal && exit.ToMeshID == node.Exit.ToMeshID {
			choose = receiver.Kind < node.Next.Kind || (receiver.Kind == node.Next.Kind && receiver.NodeID < node.Next.NodeID) ||
				(receiver == *node.Next && exit.ProvenSegmentMM > node.Exit.ProvenSegmentMM)
		}
	}
	if choose {
		node.Next, node.Exit, node.CapacityKg = &receiver, &exit, new(big.Int)
		// Store the exact comparison head independently of int64 subtraction.
		node.exitHeadMM = toMM
		node.exitDistanceMM = exit.DistanceMM
	}
}

func runoffStepDistance(point TerrainPoint, targetID, rows, cols int) int64 {
	for direction, neighbor := range runoffNeighbors(point.ID, rows, cols) {
		if neighbor == targetID {
			if distance := point.NeighborDistanceMM[direction]; distance > 0 {
				return distance
			}
			return 1
		}
	}
	return 0
}

func runoffMarineDistance(point TerrainPoint, outlet MarineOutlet, rows, cols int) int64 {
	if outlet.DistanceMM > 0 {
		return outlet.DistanceMM
	}
	return runoffStepDistance(point, outlet.ToRawID, rows, cols)
}

func exposedRunoffSurface(surface TerrainSurface) bool {
	return surface == BareLandSurface || surface == GroundedIceSurface || surface == ShelfTopSurface || surface == LakeSurface
}

func canRouteRunoff(point TerrainPoint) bool {
	return point.ElevationKnown && exposedRunoffSurface(point.Surface)
}

func sameRunoffLayer(a, b TerrainSurface) bool {
	ground := func(surface TerrainSurface) bool {
		return surface == BareLandSurface || surface == GroundedIceSurface || surface == LakeSurface
	}
	return (ground(a) && ground(b)) || (a == ShelfTopSurface && b == ShelfTopSurface)
}

func runoffAdjacent(a, b, rows, cols int) bool {
	neighbors := runoffNeighbors(a, rows, cols)
	return slices.Contains(neighbors[:], b)
}

func runoffNeighbors(id, rows, cols int) [4]int {
	row, col := id/cols, id%cols
	next := [4]int{row*cols + (col+1)%cols, -1, row*cols + (col+cols-1)%cols, -1}
	if row+1 < rows {
		next[1] = id + cols
	}
	if row > 0 {
		next[3] = id - cols
	}
	return next
}
