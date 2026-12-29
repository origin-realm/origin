package runoff

import (
	"fmt"
	"math"
	"math/bits"
)

type waterSurface struct {
	rows, cols int
	// The raw source ID is the unchanged plan's NodeID. Copy just the facts
	// needed by the routing rule so the engine does not retain the source graph.
	cells    []surfaceCell
	position []int32               // raw point -> position + 1; zero means unproved terrain
	marine   map[int]MarineBinding // only original route proofs, indexed by raw source ID
}

type surfaceCell struct {
	area, bed int64
	distance  [4]int64
	layer     TerrainSurface
	known     bool
}

// NewTerrainSpillEngine binds the existing one-face engine and, only when the
// host's versioned recipe asks for it, the same-source surface-water rule.
// It neither changes node ownership nor creates or retargets a marine route.
func NewTerrainSpillEngine(b RunoffBinding) (*SpillEngine, error) {
	if b.Drainage != nil && b.WaterSurfaceHead {
		return nil, fmt.Errorf("runoff: a fixed drainage graph cannot also select dynamic water-head faces")
	}
	e, err := NewSpillEngine(b.Graph.Plan())
	if err == nil && b.Drainage != nil {
		routes := b.MarineBindings()
		e.fixedMarine = make(map[int]MarineBinding, len(routes))
		for _, route := range routes {
			e.fixedMarine[route.FromSurfaceID] = route
		}
	}
	if err != nil || !b.WaterSurfaceHead {
		return e, err
	}
	g := b.Graph
	if b.SourceSHA256 == "" || g.Rows <= 0 || g.Cols < 2 || g.Rows > math.MaxInt32/g.Cols ||
		len(g.Nodes) == 0 || len(g.Nodes) >= math.MaxInt32 || len(g.Depressions) != 0 {
		return nil, fmt.Errorf("runoff: water-surface routing needs the original single-point D4 source")
	}
	s := &waterSurface{
		rows: g.Rows, cols: g.Cols, cells: make([]surfaceCell, len(g.Nodes)),
		position: make([]int32, g.Rows*g.Cols),
	}
	for i, node := range g.Nodes {
		if len(node.Members) != 1 {
			return nil, fmt.Errorf("runoff: water-surface routing requires a single source point at node %d", node.ID)
		}
		p := node.Members[0]
		owner, ok := g.PointNode[p.ID]
		if !ok || node.ID != owner || node.MeshID != p.ID || node.ID != p.ID || node.Surface != p.Surface ||
			p.Row < 0 || p.Row >= g.Rows || p.Col < 0 || p.Col >= g.Cols ||
			p.ID != p.Row*g.Cols+p.Col || p.AreaM2 <= 0 || p.CellID < 0 || s.position[p.ID] != 0 {
			return nil, fmt.Errorf("runoff: water-surface routing lost the source facts for node %d", node.ID)
		}
		distance := p.NeighborDistanceMM
		for direction, neighbor := range runoffNeighbors(p.ID, g.Rows, g.Cols) {
			if distance[direction] < 0 || (distance[direction] == 0 && neighbor >= 0 &&
				p.NeighborDistanceMM != [4]int64{}) {
				return nil, fmt.Errorf("runoff: water-surface distance lacks a source face at node %d", node.ID)
			}
			if p.NeighborDistanceMM == [4]int64{} {
				distance[direction] = 1 // same explicit unit-distance fixture mode as runoffStepDistance
			}
		}
		known := node.Exposed && canRouteRunoff(p)
		if node.Next != nil && node.Next.Kind == MarineReceiver &&
			(!known || node.Exit == nil || node.Exit.FromMeshID != p.ID ||
				!runoffAdjacent(p.ID, node.Exit.ToMeshID, g.Rows, g.Cols) || node.Exit.ProvenSegmentMM <= 0 ||
				node.Exit.WetNodeID != node.Next.NodeID || node.Exit.BasinID != node.Next.BasinID ||
				node.CapacityKg == nil || node.CapacityKg.Sign() != 0) {
			return nil, fmt.Errorf("runoff: water-surface routing cannot reinterpret the marine outlet at node %d", node.ID)
		}
		s.cells[i] = surfaceCell{area: p.AreaM2, bed: p.ElevationMM, distance: distance, layer: p.Surface, known: known}
		s.position[p.ID] = int32(i + 1)
	}
	routes := b.MarineBindings()
	s.marine = make(map[int]MarineBinding, len(routes))
	for _, route := range routes {
		s.marine[route.FromSurfaceID] = route
	}
	e.surface = s
	return e, nil
}

// A positive head at one observed face can displace water into its neighbor,
// including over higher ground if the source water level reaches it. This is
// a single synchronous hydrostatic exchange, not a travel speed, shallow-water
// momentum solver, terrain breach, or new river connection under an ice shelf.
// For the resting free-surface condition over uneven topography see Audusse et
// al. (2004), https://doi.org/10.1137/S1064827503431090.
func (e *SpillEngine) advanceWaterSurface(result SpillResult, nonempty []uint64, accept func(SpillPlan) bool) (SpillResult, error) {
	if len(nonempty) == 0 {
		return result, nil
	}
	s := e.surface
	const coast int32 = -1
	destination := make([]int32, len(result.Storage)) // zero = unpaid; >0 = land position + 1
	payment := make([]int64, len(result.Storage))
	incoming := make([]uint64, len(nonempty))

	// Select exactly one face from each real opening water surface. Do not
	// quote from parcels received in this land exchange. The existing marine
	// boundary takes priority only if its original opening-head proof holds.
	for wordIndex, word := range nonempty {
		for word != 0 {
			bit := bits.TrailingZeros64(word)
			word &^= uint64(1) << bit
			i := 64*wordIndex + bit
			p := e.plans[i]
			if p.Next != nil && p.Next.Kind == MarineReceiver && accept(p) {
				destination[i], payment[i] = coast, result.Storage[i].Kg
				continue
			}
			source := s.cells[i]
			if !source.known {
				continue
			}
			var steepest waterSlope
			var to int
			for d, id := range runoffNeighbors(p.NodeID, s.rows, s.cols) {
				if id < 0 || id == p.NodeID || s.position[id] == 0 {
					continue
				}
				j := int(s.position[id]) - 1
				target := s.cells[j]
				if !target.known || !sameRunoffLayer(source.layer, target.layer) {
					continue
				}
				slope := positiveWaterSlope(source, result.Storage[i].Kg, target, result.Storage[j].Kg, source.distance[d])
				if slope.positive() {
					cmp := slope.compare(steepest)
					if cmp > 0 || cmp == 0 && id < e.plans[to].NodeID {
						steepest, to = slope, j
					}
				}
			}
			if steepest.positive() {
				destination[i] = int32(to + 1)
				incoming[to/64] |= uint64(1) << (to % 64)
			}
		}
	}

	// A receiver sees the shared hydrostatic limit, not an independent full
	// credit from each neighbor. A two-column grid repeats east/west faces in
	// the raw neighbor list, but it still only gives one donor per source.
	for wordIndex, word := range incoming {
		for word != 0 {
			bit := bits.TrailingZeros64(word)
			word &^= uint64(1) << bit
			to := 64*wordIndex + bit
			var ids [4]int
			var donors [4]waterColumn
			count := 0
			for d, id := range runoffNeighbors(e.plans[to].NodeID, s.rows, s.cols) {
				if id < 0 || s.position[id] == 0 || s.cols == 2 && d == 2 {
					continue
				}
				from := int(s.position[id]) - 1
				if destination[from] != int32(to+1) {
					continue
				}
				ids[count] = from
				donors[count] = s.cells[from].column(result.Storage[from].Kg)
				count++
			}
			if count == 0 {
				return SpillResult{}, fmt.Errorf("runoff: selected surface receiver lacks its real source faces")
			}
			amounts := balanceWaterLevel(s.cells[to].column(result.Storage[to].Kg), donors[:count])
			for i, from := range ids[:count] {
				payment[from] = amounts[i]
			}
		}
	}

	var transferCount int
	for _, kg := range payment {
		if kg > 0 {
			transferCount++
		}
	}
	if transferCount != 0 {
		result.Transfers = make([]SpillReceipt, 0, transferCount)
	}
	for i, kg := range payment {
		if kg == 0 {
			continue
		}
		var to Receiver
		if destination[i] == coast {
			to = *e.plans[i].Next
		} else {
			to = Receiver{Kind: SurfaceReceiver, NodeID: e.plans[destination[i]-1].NodeID}
		}
		left, parcel, err := splitLiquid(result.Storage[i], kg)
		if err != nil {
			return SpillResult{}, err
		}
		result.Storage[i] = left
		result.Transfers = append(result.Transfers, SpillReceipt{FromSurfaceID: e.plans[i].NodeID, To: to, Parcel: parcel})
	}
	for _, transfer := range result.Transfers {
		if transfer.To.Kind == SurfaceReceiver {
			i := e.index[transfer.To.NodeID]
			pool, err := addLiquid(result.Storage[i], transfer.Parcel)
			if err != nil {
				return SpillResult{}, err
			}
			result.Storage[i] = pool
		}
	}
	for i, stock := range result.Storage {
		if stock.Kg == 0 || payment[i] != 0 {
			continue
		}
		p := e.plans[i]
		reason := "no-positive-surface-transfer"
		if p.Next != nil && p.Next.Kind == MarineReceiver && !accept(p) {
			reason = "marine-recipient-unconfirmed"
		}
		result.HeldLiquid = append(result.HeldLiquid, HeldLiquid{NodeID: p.NodeID, Kg: stock.Kg, Reason: reason})
	}
	return result, nil
}

func (c surfaceCell) column(mass int64) waterColumn {
	return waterColumn{bed: c.bed, area: c.area, mass: mass}
}
