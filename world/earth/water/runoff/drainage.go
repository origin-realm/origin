package runoff

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"slices"
)

// WithDrainageTable replaces the routing predicate, not the settlement rule.
// It binds the exact manifest bytes to a declared SHA-256 and checks routes.csv
// before creating a new graph identity. Source ownership and order are unchanged.
func WithDrainageTable(b RunoffBinding, dir, expectedSHA256 string) (RunoffBinding, error) {
	return withDrainageTable(b, dir, expectedSHA256, nil)
}

// WithIceSurfaceDrainageTable validates the separately reviewed ice-only
// version while preserving the predecessor's bare rows and local shore rights.
func WithIceSurfaceDrainageTable(b RunoffBinding, dir, expectedSHA256 string, baseline IceDrainageBaseline) (RunoffBinding, error) {
	return withDrainageTable(b, dir, expectedSHA256, &baseline)
}

func withDrainageTable(b RunoffBinding, dir, expectedSHA256 string, baseline *IceDrainageBaseline) (RunoffBinding, error) {
	graph := b.Graph
	if b.WaterSurfaceHead || b.Drainage != nil || !drainageDigest(b.SourceSHA256) ||
		graph.Rows < 1 || graph.Cols < 2 || graph.Rows > math.MaxInt32/graph.Cols ||
		len(graph.Nodes) == 0 || len(graph.Nodes) > graph.Rows*graph.Cols || len(graph.Depressions) != 0 {
		return RunoffBinding{}, fmt.Errorf("runoff: drainage requires the original checked singleton mesh and fixed one-face settlement")
	}
	d, err := loadDrainageTable(b, dir, expectedSHA256, baseline)
	if err != nil {
		return RunoffBinding{}, err
	}
	if err := d.checkPaths(graph); err != nil {
		return RunoffBinding{}, err
	}
	graph, err = d.bindEdges(graph, b.MarineOutlets, b.closedShore)
	if err != nil {
		return RunoffBinding{}, err
	}
	identity := sha256.Sum256([]byte("runoff-terrain-drainage/v1\n" + b.SourceSHA256 + "\n" + d.SHA256() + "\n"))
	b.SourceSHA256 = hex.EncodeToString(identity[:])
	b.Graph, b.Drainage = graph, d
	return b, nil
}

func drainagePoint(graph RunoffGraph, i int) (TerrainPoint, error) {
	node := graph.Nodes[i]
	if len(node.Members) != 1 || (i > 0 && graph.Nodes[i-1].ID >= node.ID) {
		return TerrainPoint{}, fmt.Errorf("runoff: drainage needs original ordered single-point supports")
	}
	p := node.Members[0]
	owner, exists := graph.PointNode[p.ID]
	if !exists || owner != node.ID || node.ID != p.ID || node.MeshID != p.ID || node.Surface != p.Surface ||
		p.Row < 0 || p.Row >= graph.Rows || p.Col < 0 || p.Col >= graph.Cols || p.ID != p.Row*graph.Cols+p.Col ||
		p.AreaM2 <= 0 || p.CellID < 0 || !node.Exposed || !p.ElevationKnown ||
		(p.Surface != BareLandSurface && p.Surface != GroundedIceSurface && p.Surface != ShelfTopSurface) {
		return TerrainPoint{}, fmt.Errorf("runoff: drainage point %d lacks its original terrain support", node.ID)
	}
	return p, nil
}

func (d *DrainageTable) index(raw int32) int {
	if raw < 0 || int(raw) >= len(d.position) {
		return -1
	}
	return int(d.position[raw]) - 1
}

func (d *DrainageTable) checkPaths(graph RunoffGraph) error {
	seaByWet := make(map[int32]int32)
	for i, row := range d.entries {
		raw := graph.Nodes[i].ID
		end := d.index(row.terminal)
		if end < 0 || d.entries[end].next != -1 || !sameDrainageEnd(row, d.entries[end]) {
			return fmt.Errorf("runoff: drainage point %d has no matching terminal", raw)
		}
		if row.next >= 0 {
			next := d.index(row.next)
			if row.wet >= 0 || next < 0 || !runoffAdjacent(raw, int(row.next), graph.Rows, graph.Cols) ||
				!sameDrainageEnd(row, d.entries[next]) {
				return fmt.Errorf("runoff: drainage point %d lacks an adjacent step to its claimed destination", raw)
			}
			to := d.entries[next].surface
			validLayer := sameRunoffLayer(row.surface, to) && (row.surface != BareLandSurface || to == BareLandSurface)
			if d.iceSurface {
				validLayer = validLayer || (row.surface != BareLandSurface && (to == BareLandSurface || d.hasIceEscapeAt(end)))
			}
			if !validLayer {
				return fmt.Errorf("runoff: drainage point %d would cross an unsupported terrain layer", raw)
			}
			if d.evidence[row.evidence].Role == "ice_redirect" {
				other := d.IceRedirectDomain(int(row.next))
				if other != "" && other != d.IceRedirectDomain(raw) {
					return fmt.Errorf("runoff: redirected ice edge at %d borrows the other original ice catchment", raw)
				}
			}
			continue
		}
		marine := row.kind == drainageExternal || row.kind == drainageLocalMarineClosed
		if int(row.terminal) != raw || marine != (row.wet >= 0) {
			return fmt.Errorf("runoff: drainage point %d has an inconsistent terminal or marine face", raw)
		}
		if row.kind == drainageEndorheic && (row.surface != BareLandSurface || d.evidence[row.evidence].Role != "hydrography") {
			return fmt.Errorf("runoff: endorheic terminal %d needs independent basin evidence and bare surface", raw)
		}
		if row.wet >= 0 {
			if previous, exists := seaByWet[row.wet]; exists && previous != row.destination {
				return fmt.Errorf("runoff: marine raw point %d has conflicting destinations", row.wet)
			}
			seaByWet[row.wet] = row.destination
		}
	}
	// The terminal agrees on every edge. Follow each path to prove it really
	// ends, and count actual D4 faces backward from the checked destination.
	const walking, done = 1, 2
	seen := make([]uint8, len(d.entries))
	var path []int
	for start := range d.entries {
		if seen[start] != 0 {
			continue
		}
		path = path[:0]
		at := start
		for at >= 0 && seen[at] == 0 {
			seen[at] = walking
			path = append(path, at)
			at = d.index(d.entries[at].next)
		}
		if at >= 0 && seen[at] == walking {
			return fmt.Errorf("runoff: drainage path from point %d contains a cycle", graph.Nodes[start].ID)
		}
		steps := 0
		if at >= 0 {
			steps = int(d.entries[at].steps) + 1
		} else if d.entries[path[len(path)-1]].wet >= 0 {
			steps = 1
		}
		for i := len(path) - 1; i >= 0; i-- {
			index := path[i]
			d.entries[index].steps = int32(steps)
			seen[index] = done
			steps++
		}
	}
	return nil
}

func sameDrainageEnd(a, b drainageEntry) bool {
	return a.terminal == b.terminal && a.kind == b.kind && a.destination == b.destination
}

// A connection between ice-top kinds cannot terminate on an isolated pocket of ice or
// claim a closed wet contact as its own outlet. Inland routes may hand off to
// the real bare graph, which decides the remainder of their full destination.
func (d *DrainageTable) hasIceEscapeAt(end int) bool {
	return end >= 0 && (d.entries[end].surface == BareLandSurface ||
		(d.entries[end].kind == drainageExternal && d.entries[end].wet >= 0))
}

func (d *DrainageTable) bindEdges(graph RunoffGraph, marine, closed []MarineOutlet) (RunoffGraph, error) {
	shore := make(map[[2]int]MarineOutlet, len(marine)+len(closed))
	for _, places := range [][]MarineOutlet{marine, closed} {
		for _, outlet := range places {
			pair := [2]int{outlet.FromID, outlet.ToRawID}
			if previous, exists := shore[pair]; exists && previous != outlet {
				return RunoffGraph{}, fmt.Errorf("runoff: conflicting marine proof for face %v", pair)
			}
			shore[pair] = outlet
		}
	}
	type initialDatum struct {
		level int64
		name  string
	}
	localDatum := make(map[int]initialDatum)
	localNameByBasin := make(map[int]int32)
	localBasinByName := make(map[int32]int)
	d.terminalWet = make(map[int32]Receiver)
	localCount := 0
	graph.Nodes = slices.Clone(graph.Nodes)
	zeroCapacity := new(big.Int)
	for i := range graph.Nodes {
		node, row := &graph.Nodes[i], d.entries[i]
		point := node.Members[0]
		oldNext, oldWet := -1, -1
		if node.Next != nil {
			if node.Exit == nil || node.Exit.IsSaddle || node.CapacityKg == nil || node.CapacityKg.Sign() != 0 {
				return RunoffGraph{}, fmt.Errorf("runoff: drainage point %d has a non-original baseline exit", node.ID)
			}
			if node.Next.Kind == SurfaceReceiver {
				oldNext = node.Exit.ToMeshID
			} else {
				oldWet = node.Exit.ToMeshID
			}
		}
		changed := oldNext != int(row.next) || oldWet != int(row.wet)
		local := row.kind == drainageLocalMarineClosed && row.wet >= 0
		if changed && row.surface != BareLandSurface {
			role := d.evidence[row.evidence].Role
			if !d.iceSurface || (role != "ice_surface" && role != "ice_redirect") || row.source || local ||
				(row.next < 0 && row.wet < 0) || !d.hasIceEscapeAt(d.index(row.terminal)) {
				return RunoffGraph{}, fmt.Errorf("runoff: drainage ice point %d cannot replace its original D4 face without an ice escape route", node.ID)
			}
		} else if changed && !local && d.evidence[row.evidence].Role != "hydrography" {
			// Excluding an old bare-to-ice step doesn't assert a new river.
			oldDestination := d.index(int32(oldNext))
			excludedIce := row.kind == drainageUnknown && row.next == -1 && oldDestination >= 0 &&
				d.entries[oldDestination].surface == GroundedIceSurface
			if !excludedIce {
				return RunoffGraph{}, fmt.Errorf("runoff: drainage point %d needs hydrography evidence to change its original face", node.ID)
			}
		}
		if row.surface == BareLandSurface && !row.pond() {
			node.MayEvaporate = false
		}
		if row.wet >= 0 {
			outlet, exists := shore[[2]int{node.ID, int(row.wet)}]
			if !exists || d.index(row.wet) >= 0 {
				return RunoffGraph{}, fmt.Errorf("runoff: drainage point %d names an unproved shore face %d", node.ID, row.wet)
			}
			valid, err := proveRunoffMarine(graph.Rows, graph.Cols, point, outlet)
			if err != nil || (!local && !valid) {
				return RunoffGraph{}, fmt.Errorf("runoff: drainage point %d names an unproved ocean face %d", node.ID, row.wet)
			}
			if local {
				spec, exists := d.localOutlets[node.ID]
				if !exists || point.Surface != BareLandSurface || outlet.ProvenSegmentMM <= 0 || outlet.OceanConnected ||
					outlet.ToRawID != *spec.WetRawID || outlet.BasinID != *spec.SourceBasinID || outlet.WetNodeID != *spec.WetNodeID ||
					d.evidence[row.evidence].ID != spec.EvidenceID || *spec.SillMM != point.ElevationMM {
					return RunoffGraph{}, fmt.Errorf("runoff: local drainage at %d is not the verified closed wet shore and sill", node.ID)
				}
				datum := initialDatum{*spec.InitialHeadMM, spec.Datum}
				if previous, exists := localDatum[outlet.WetNodeID]; exists && previous != datum {
					return RunoffGraph{}, fmt.Errorf("runoff: local drainage into wet node %d has conflicting head datums", outlet.WetNodeID)
				}
				localDatum[outlet.WetNodeID] = datum
				name, basin := row.destination, outlet.BasinID
				if oldName, exists := localNameByBasin[basin]; exists && oldName != name {
					return RunoffGraph{}, fmt.Errorf("runoff: local source basin %d has conflicting destination names", basin)
				}
				if oldBasin, exists := localBasinByName[name]; exists && oldBasin != basin {
					return RunoffGraph{}, fmt.Errorf("runoff: local destination %q combines distinct source basins", d.destinations[name])
				}
				localNameByBasin[basin], localBasinByName[name] = name, basin
				localCount++
			}
			to := Receiver{Kind: MarineReceiver, NodeID: outlet.WetNodeID, BasinID: outlet.BasinID}
			if changed {
				node.Next = &to
				node.Exit = &RunoffExit{FromMeshID: point.ID, ToMeshID: outlet.ToRawID, FromSurface: point.Surface,
					WetNodeID: outlet.WetNodeID, BasinID: outlet.BasinID, HeatReserveID: outlet.HeatReserveID,
					ProvenSegmentMM: outlet.ProvenSegmentMM, DistanceMM: runoffMarineDistance(point, outlet, graph.Rows, graph.Cols)}
				node.CapacityKg = zeroCapacity
			} else if *node.Next != to {
				return RunoffGraph{}, fmt.Errorf("runoff: original receiver at %d disagrees with the verified raw shore", node.ID)
			}
			d.terminalWet[row.terminal] = to
			continue
		}
		if !changed {
			continue
		}
		if row.next < 0 {
			node.Next, node.Exit, node.CapacityKg = nil, nil, nil
			continue
		}
		neighbor := graph.Nodes[d.index(row.next)].Members[0]
		node.Next = &Receiver{Kind: SurfaceReceiver, NodeID: neighbor.ID}
		node.Exit = &RunoffExit{FromMeshID: point.ID, ToMeshID: neighbor.ID, FromSurface: point.Surface,
			ToSurface: neighbor.Surface, WetNodeID: -1, BasinID: -1, HeatReserveID: neighbor.HeatReserveID,
			DistanceMM: runoffStepDistance(point, neighbor.ID, graph.Rows, graph.Cols)}
		node.CapacityKg = zeroCapacity
	}
	if localCount != len(d.localOutlets) {
		return RunoffGraph{}, fmt.Errorf("runoff: drainage has unused local outlet evidence")
	}
	return graph, nil
}
