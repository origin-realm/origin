package runoff

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/world/earth/model"
)

type RunoffSurfaceDiagnostics struct {
	Points, DownhillOutlets, MarineOutlets, Retained                 int
	FlatRetained, LocalPitRetained, UnprovedBoundaryRetained         int
	AreaM2, DownhillAreaM2, MarineAreaM2, RetainedAreaM2, ResidualM2 int64
	MarineReachablePoints, TerminalRetentionPoints                   int
	MarineReachableAreaM2, TerminalRetentionAreaM2                   int64
}

type RunoffBindingDiagnostics struct {
	RawRows, RawCols                             int
	ClassPoints                                  [4]int
	ClassAreaM2, GridClassAreaM2, AreaResidualM2 [4]int64
	ActiveOceanAreaM2, UnknownWetAreaM2          int64
	RawOceanShoreSegments, OutwardShoreSegments  int
	UnknownWetShoreSegments                      int
	GroundedIce, BareLand, ShelfTop              RunoffSurfaceDiagnostics
	ProvedDepressions                            int
	SourceVerticalDatum, MarineHeadConvention    string
	MarineHeadKnown                              bool
	MarineHeadMM                                 int64
	SelectionRule, DistanceRule                  string
}

type RunoffBinding struct {
	Graph                                                 RunoffGraph
	SourceSHA256, OrogManifestSHA256, CoastManifestSHA256 string
	IceSupportManifestSHA256                              string
	// Diagnostics describes the unconditioned source D4 baseline. Drainage, if
	// supplied, separately records the chosen route and attribution per point.
	Diagnostics   RunoffBindingDiagnostics
	MarineOutlets []MarineOutlet
	Drainage      *DrainageTable `json:"-"`
	closedShore   []MarineOutlet // observed raw geometry only, no permission or head
	// WaterSurfaceHead is an explicit versioned host rule. The checked
	// source, the original D4 graph and its marine bindings are unchanged.
	WaterSurfaceHead bool `json:"-"`
}

// TerrainSeaHead is an explicit host convention, not something inferred from
// the mask or the bare value Orog=0. An unbound head cannot fund a marine exit.
type TerrainSeaHead struct {
	Known      bool
	MM         int64
	Convention string
}

// LoadRunoffTopology binds raw Orog millimetres to the already checked joint
// support and the coast graph's exact wet-node identities. It does not infer
// lake bathymetry, fill flat terrain, add saddle certificates, or route under
// a floating shelf. Sea head zero is admitted only where this source's open
// class has Orog==0 and the coast node is explicitly seed-connected ocean.
//
// HeatReserveID remains -1: a raw point index is not an existing thermal bank.
// Geometric exposure is retained on graph nodes; a host must bind actual heat
// accounts and grants before enabling evaporation. Nothing here advances V2.
func LoadRunoffTopology(coastDir, supportDir, orogDir string, grid model.Grid) (RunoffBinding, error) {
	return LoadRunoffTopologyAtHead(coastDir, supportDir, orogDir, grid, TerrainSeaHead{})
}

// LoadRunoffTopologyAtHead additionally admits a named, explicitly prescribed
// initial water head in the source reference frame. It does not assert that
// this is a measured absolute sea level or silently substitute future eta.
func LoadRunoffTopologyAtHead(coastDir, supportDir, orogDir string, grid model.Grid, head TerrainSeaHead) (RunoffBinding, error) {
	if head.Known && head.Convention == "" {
		return RunoffBinding{}, fmt.Errorf("runoff: a prescribed marine head needs its declared convention")
	}
	core, coreSHA, err := loadRunoffManifest(coastDir)
	if err != nil {
		return RunoffBinding{}, err
	}
	support, supportSHA, err := loadRunoffManifest(supportDir)
	if err != nil {
		return RunoffBinding{}, err
	}
	orog, orogSHA, err := loadRunoffManifest(orogDir)
	if err != nil {
		return RunoffBinding{}, err
	}
	shape := support.SourceShape
	if core.Schema != "coast-point-graph/v1" || support.Schema != "coast-ice-support/v1" ||
		orog.Schema != "soliii-runoff-orog/v1" || len(shape) != 2 || shape[0] <= 0 || shape[1] < 2 ||
		shape[0] > math.MaxInt32/shape[1] || !runoffSameShape(core.Geometry.SourceShape, shape) ||
		!runoffSameShape(orog.Shape, shape) || support.CoreSHA256 != coreSHA ||
		orog.CoreSHA256 != coreSHA || orog.IceSupportSHA256 != supportSHA ||
		support.JointSHA256 != core.Source.JointSHA256 || support.SourceSHA256 != core.Source.SHA256 ||
		orog.SourceSHA256 != support.SourceSHA256 || core.Geometry.RadiusM <= 0 {
		return RunoffBinding{}, fmt.Errorf("runoff: incompatible Orog, ice-support and coastal identities")
	}
	if grid.Rows <= 0 || grid.Cols <= 0 || grid.Rows > math.MaxInt32/grid.Cols ||
		len(grid.Cells) != grid.Rows*grid.Cols || shape[0]%grid.Rows != 0 || shape[1]%grid.Cols != 0 {
		return RunoffBinding{}, fmt.Errorf("runoff: raw support does not divide the requested joint grid")
	}
	level := ""
	for name, value := range core.Levels {
		if value.Rows == grid.Rows && value.Cols == grid.Cols {
			if level != "" || filepath.Base(name) != name {
				return RunoffBinding{}, fmt.Errorf("runoff: ambiguous coastal grid level")
			}
			level = name
		}
	}
	if level == "" {
		return RunoffBinding{}, fmt.Errorf("runoff: coastal grid level is absent")
	}
	class, err := loadRunoffLayer(supportDir, support, "source_class.i1", "|i1", shape, "")
	if err != nil {
		return RunoffBinding{}, err
	}
	area, err := loadRunoffI8(supportDir, support, "source_area_m2.i8", shape)
	if err != nil {
		return RunoffBinding{}, err
	}
	iceArea, err := loadRunoffI8(supportDir, support, "source_ice_area_m2.i8", shape)
	if err != nil {
		return RunoffBinding{}, err
	}
	wetArea, err := loadRunoffI8(coastDir, core, "source_point_area.i8", shape)
	if err != nil {
		return RunoffBinding{}, err
	}
	height, err := loadRunoffI4(orogDir, orog, "orog_mm.i4", shape, "mm")
	if err != nil {
		return RunoffBinding{}, err
	}
	pointIndex, err := loadRunoffI4(orogDir, orog, "source_point_index.i4", shape, "source point index")
	if err != nil {
		return RunoffBinding{}, err
	}
	latitudes, err := loadRunoffF8(supportDir, support, "source_lat.f8", []int{shape[0]})
	if err != nil {
		return RunoffBinding{}, err
	}
	longitudes, err := loadRunoffF8(supportDir, support, "source_lon.f8", []int{shape[1]})
	if err != nil {
		return RunoffBinding{}, err
	}
	for i, latitude := range latitudes {
		if math.IsNaN(latitude) || math.IsInf(latitude, 0) || latitude <= -90 || latitude >= 90 ||
			(i > 0 && latitude <= latitudes[i-1]) {
			return RunoffBinding{}, fmt.Errorf("runoff: invalid native source latitude centers")
		}
	}
	for i, longitude := range longitudes {
		if math.IsNaN(longitude) || math.IsInf(longitude, 0) || longitude < 0 || longitude >= 360 ||
			(i > 0 && longitude <= longitudes[i-1]) {
			return RunoffBinding{}, fmt.Errorf("runoff: invalid native source longitude centers")
		}
	}
	nodeMap, err := loadRunoffI4(coastDir, core, level+"_source_node.i4", shape, "")
	if err != nil {
		return RunoffBinding{}, err
	}
	basins, err := loadRunoffI4(coastDir, core, "source_basin.i4", shape, "")
	if err != nil {
		return RunoffBinding{}, err
	}
	nodeSpec, exists := core.Files[level+"_nodes.i8"]
	if !exists || len(nodeSpec.Shape) != 2 || nodeSpec.Shape[1] != 7 {
		return RunoffBinding{}, fmt.Errorf("runoff: invalid coastal wet-node metadata")
	}
	nodes, err := loadRunoffI8(coastDir, core, level+"_nodes.i8", nodeSpec.Shape)
	if err != nil {
		return RunoffBinding{}, err
	}
	binding := RunoffBinding{OrogManifestSHA256: orogSHA, CoastManifestSHA256: coreSHA, IceSupportManifestSHA256: supportSHA}
	d := &binding.Diagnostics
	d.RawRows, d.RawCols = shape[0], shape[1]
	d.SourceVerticalDatum, d.MarineHeadConvention = orog.Source.VerticalDatum, head.Convention
	d.MarineHeadKnown, d.MarineHeadMM = head.Known, head.MM
	d.SelectionRule = "greatest strict D4 elevation-drop/distance; exact integer cross product; target raw point ID breaks ties"
	d.DistanceRule = "great-circle source-point center distance from SHA-bound native lat/lon, rounded once to integer mm"
	areaSums := make([][4]int64, len(grid.Cells))
	nodeSums := make([]int64, nodeSpec.Shape[0])
	rowGroup, colGroup := shape[0]/grid.Rows, shape[1]/grid.Cols
	points := make([]TerrainPoint, 0)
	for i, rawKind := range class {
		if rawKind > 3 || pointIndex[i] != int32(i) || area[i] < 0 {
			return RunoffBinding{}, fmt.Errorf("runoff: invalid source class, order or support")
		}
		kind := int(rawKind)
		cellID := (i/shape[1])/rowGroup*grid.Cols + (i%shape[1])/colGroup
		cell := grid.Cells[cellID]
		if !cell.JointKnown || cell.Row != cellID/grid.Cols || cell.Col != cellID%grid.Cols ||
			cell.AreaM2 <= 0 || area[i] > cell.AreaM2-areaSums[cellID][kind] ||
			d.ClassAreaM2[kind] > math.MaxInt64-area[i] {
			return RunoffBinding{}, fmt.Errorf("runoff: source is not bound to exact joint cell support")
		}
		areaSums[cellID][kind] += area[i]
		d.ClassPoints[kind]++
		d.ClassAreaM2[kind] += area[i]
		wantIce, wantWet := int64(0), int64(0)
		if kind == 0 || kind == 2 {
			wantIce = area[i]
		}
		if kind == 3 {
			wantWet = area[i]
		}
		if iceArea[i] != wantIce || wetArea[i] != wantWet {
			return RunoffBinding{}, fmt.Errorf("runoff: raw class and wet/ice support disagree")
		}
		if kind == 3 {
			if height[i] != 0 || nodeMap[i] < 0 || int(nodeMap[i]) >= len(nodeSums) {
				return RunoffBinding{}, fmt.Errorf("runoff: unproved marine datum or missing raw wet node")
			}
			node := nodes[int(nodeMap[i])*7 : int(nodeMap[i])*7+7]
			if node[0] != int64(cellID) || node[1] != int64(cell.Row) || node[2] != int64(cell.Col) ||
				node[4] != int64(basins[i]) || node[4] < 0 || (node[6] != 0 && node[6] != 1) ||
				area[i] > node[5]-nodeSums[nodeMap[i]] {
				return RunoffBinding{}, fmt.Errorf("runoff: invalid raw wet-node/basin binding")
			}
			nodeSums[nodeMap[i]] += area[i]
			if node[6] == 1 {
				d.ActiveOceanAreaM2 += area[i]
			} else {
				d.UnknownWetAreaM2 += area[i]
			}
			continue
		}
		if nodeMap[i] != -1 || basins[i] != -1 {
			return RunoffBinding{}, fmt.Errorf("runoff: wet identity is assigned to a terrain support")
		}
		if area[i] == 0 {
			continue
		}
		surface := [3]TerrainSurface{GroundedIceSurface, BareLandSurface, ShelfTopSurface}[kind]
		points = append(points, TerrainPoint{ID: i, Row: i / shape[1], Col: i % shape[1], Surface: surface,
			AreaM2: area[i], ElevationMM: int64(height[i]), ElevationKnown: true, CellID: cellID, HeatReserveID: -1,
			NeighborDistanceMM: runoffNativeDistances(i/shape[1], i%shape[1], latitudes, longitudes, core.Geometry.RadiusM)})
	}
	for i, cell := range grid.Cells {
		expected := [4]int64{cell.LandIceM2, cell.LandNoIceM2, cell.NonLandIceM2, cell.OpenSeaM2}
		if areaSums[i] != expected {
			return RunoffBinding{}, fmt.Errorf("runoff: per-cell raw/joint class residual")
		}
		var total int64
		for kind, expectedArea := range expected {
			if expectedArea < 0 || expectedArea > cell.AreaM2-total || d.GridClassAreaM2[kind] > math.MaxInt64-expectedArea {
				return RunoffBinding{}, fmt.Errorf("runoff: joint class area exceeds representation")
			}
			total += expectedArea
			d.GridClassAreaM2[kind] += expectedArea
		}
		if total != cell.AreaM2 {
			return RunoffBinding{}, fmt.Errorf("runoff: joint whole-cell area residual")
		}
	}
	for node, sum := range nodeSums {
		if sum != nodes[node*7+5] {
			return RunoffBinding{}, fmt.Errorf("runoff: wet-node exact area residual")
		}
	}
	for kind := range d.AreaResidualM2 {
		d.AreaResidualM2[kind] = d.ClassAreaM2[kind] - d.GridClassAreaM2[kind]
	}
	outlets := make([]MarineOutlet, 0)
	for _, point := range points {
		for direction, rawID := range runoffNeighbors(point.ID, shape[0], shape[1]) {
			if rawID < 0 || class[rawID] != 3 {
				continue
			}
			nodeID := int(nodeMap[rawID])
			node := nodes[nodeID*7 : nodeID*7+7]
			length := runoffRawFaceLengthMM(point.Row, direction, shape[0], shape[1], core.Geometry.RadiusM)
			if node[6] != 1 {
				d.UnknownWetShoreSegments++
				if point.Surface == BareLandSurface && wetArea[rawID] > 0 && length > 0 {
					binding.closedShore = append(binding.closedShore, MarineOutlet{FromID: point.ID, ToRawID: rawID,
						WetNodeID: nodeID, BasinID: int(node[4]), HeatReserveID: -1, ProvenSegmentMM: length,
						DistanceMM: point.NeighborDistanceMM[direction]})
				}
				continue
			}
			if length <= 0 {
				return RunoffBinding{}, fmt.Errorf("runoff: nonpositive proved shoreline face length")
			}
			d.RawOceanShoreSegments++
			if head.Known && point.ElevationMM > head.MM {
				d.OutwardShoreSegments++
			}
			outlets = append(outlets, MarineOutlet{FromID: point.ID, ToRawID: rawID, WetNodeID: nodeID,
				BasinID: int(node[4]), HeatReserveID: -1, ProvenSegmentMM: length,
				WaterLevelMM: head.MM, LevelKnown: head.Known, OceanConnected: true, DistanceMM: point.NeighborDistanceMM[direction]})
		}
	}
	binding.Graph, err = BuildRunoffGraph(shape[0], shape[1], points, outlets, nil)
	if err != nil {
		return RunoffBinding{}, err
	}
	binding.MarineOutlets = outlets
	reachable := runoffMarineReachability(binding.Graph, len(class))
	for index, node := range binding.Graph.Nodes {
		point := node.Members[0]
		var summary *RunoffSurfaceDiagnostics
		switch point.Surface {
		case GroundedIceSurface:
			summary = &d.GroundedIce
		case BareLandSurface:
			summary = &d.BareLand
		default:
			summary = &d.ShelfTop
		}
		summary.Points++
		summary.AreaM2 += point.AreaM2
		if reachable[index] {
			summary.MarineReachablePoints++
			summary.MarineReachableAreaM2 += point.AreaM2
		} else {
			summary.TerminalRetentionPoints++
			summary.TerminalRetentionAreaM2 += point.AreaM2
		}
		switch {
		case node.Next != nil && node.Next.Kind == SurfaceReceiver:
			summary.DownhillOutlets++
			summary.DownhillAreaM2 += point.AreaM2
		case node.Next != nil:
			summary.MarineOutlets++
			summary.MarineAreaM2 += point.AreaM2
		default:
			summary.Retained++
			summary.RetainedAreaM2 += point.AreaM2
			flat, closed := runoffRetainedShape(point, class, height, shape[0], shape[1])
			if flat {
				summary.FlatRetained++
			} else if closed {
				summary.LocalPitRetained++
			} else {
				summary.UnprovedBoundaryRetained++
			}
		}
	}
	for _, summary := range []*RunoffSurfaceDiagnostics{&d.GroundedIce, &d.BareLand, &d.ShelfTop} {
		summary.ResidualM2 = summary.AreaM2 - summary.DownhillAreaM2 - summary.MarineAreaM2 - summary.RetainedAreaM2
		if summary.ResidualM2 != 0 {
			return RunoffBinding{}, fmt.Errorf("runoff: routing/retention support residual")
		}
	}
	fingerprint := sha256.Sum256([]byte(fmt.Sprintf("runoff-terrain-binding/v1\n%s\n%s\n%s\n%d,%d\n",
		coreSHA, supportSHA, orogSHA, grid.Rows, grid.Cols)))
	fingerprint = sha256.Sum256([]byte(fmt.Sprintf("%x\n%t,%d,%s\n", fingerprint, head.Known, head.MM, head.Convention)))
	binding.SourceSHA256 = hex.EncodeToString(fingerprint[:])
	return binding, nil
}

// Reachability is a property of the checked static graph, not a travel time
// or a claim that the reconstructed DEM is a conditioned river catchment.
func runoffMarineReachability(graph RunoffGraph, rawCount int) []bool {
	position := make([]int, rawCount)
	for i := range position {
		position[i] = -1
	}
	for index, node := range graph.Nodes {
		position[node.ID] = index
	}
	memo := make([]uint8, len(graph.Nodes))
	path := make([]int, 0)
	for start := range graph.Nodes {
		if memo[start] != 0 {
			continue
		}
		current, terminal := start, uint8(1)
		path = path[:0]
		for memo[current] == 0 {
			path = append(path, current)
			next := graph.Nodes[current].Next
			if next == nil {
				break
			}
			if next.Kind == MarineReceiver {
				terminal = 2
				break
			}
			current = position[next.NodeID]
		}
		if memo[current] != 0 {
			terminal = memo[current]
		}
		for _, index := range path {
			memo[index] = terminal
		}
	}
	reachable := make([]bool, len(memo))
	for index, value := range memo {
		reachable[index] = value == 2
	}
	return reachable
}

func runoffRetainedShape(point TerrainPoint, class []byte, height []int32, rows, cols int) (flat, closed bool) {
	closed = true
	for _, id := range runoffNeighbors(point.ID, rows, cols) {
		if id < 0 {
			continue
		}
		kind := class[id]
		if kind == 3 {
			closed = false // a water mask does not prove a retaining solid sill
			continue
		}
		surface := [3]TerrainSurface{GroundedIceSurface, BareLandSurface, ShelfTopSurface}[kind]
		if !sameRunoffLayer(point.Surface, surface) {
			closed = false
			continue
		}
		if int64(height[id]) == point.ElevationMM {
			flat = true
		}
		if int64(height[id]) < point.ElevationMM {
			closed = false
		}
	}
	return flat, closed
}

func runoffRawFaceLengthMM(row, direction, rows, cols int, radius float64) int64 {
	if direction == 0 || direction == 2 {
		return int64(math.Round(radius * math.Pi / float64(rows) * 1000))
	}
	edgeRow := row
	if direction == 1 {
		edgeRow++
	}
	latitude := -math.Pi/2 + float64(edgeRow)*math.Pi/float64(rows)
	return int64(math.Round(radius * math.Cos(latitude) * 2 * math.Pi / float64(cols) * 1000))
}

func runoffNativeDistances(row, col int, latitudes, longitudes []float64, radius float64) [4]int64 {
	var distances [4]int64
	latitude := latitudes[row] * math.Pi / 180
	for direction, nextCol := range [2]int{(col + 1) % len(longitudes), (col + len(longitudes) - 1) % len(longitudes)} {
		delta := math.Abs(longitudes[col]-longitudes[nextCol]) * math.Pi / 180
		if delta > math.Pi {
			delta = 2*math.Pi - delta
		}
		angle := 2 * math.Asin(math.Min(1, math.Abs(math.Cos(latitude)*math.Sin(delta/2))))
		distances[direction*2] = int64(math.Round(radius * angle * 1000))
	}
	if row+1 < len(latitudes) {
		distances[1] = int64(math.Round(radius * (latitudes[row+1] - latitudes[row]) * math.Pi / 180 * 1000))
	}
	if row > 0 {
		distances[3] = int64(math.Round(radius * (latitudes[row] - latitudes[row-1]) * math.Pi / 180 * 1000))
	}
	return distances
}

type runoffFileSpec struct {
	Shape  []int  `json:"shape"`
	Dtype  string `json:"dtype"`
	Units  string `json:"units"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type runoffSourceManifest struct {
	Schema           string `json:"schema"`
	SourceSHA256     string `json:"source_sha256"`
	CoreSHA256       string `json:"core_manifest_sha256"`
	JointSHA256      string `json:"joint_manifest_sha256"`
	IceSupportSHA256 string `json:"ice_support_manifest_sha256"`
	Shape            []int  `json:"shape"`
	SourceShape      []int  `json:"source_shape"`
	Source           struct {
		SHA256        string `json:"sha256"`
		JointSHA256   string `json:"joint_manifest_sha256"`
		VerticalDatum string `json:"vertical_datum"`
	} `json:"source"`
	Geometry struct {
		SourceShape []int   `json:"source_shape"`
		RadiusM     float64 `json:"radius_m"`
	} `json:"geometry"`
	Levels map[string]struct {
		Rows, Cols int
	} `json:"levels"`
	Files map[string]runoffFileSpec `json:"files"`
}

func loadRunoffManifest(dir string) (runoffSourceManifest, string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return runoffSourceManifest{}, "", err
	}
	var manifest runoffSourceManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return runoffSourceManifest{}, "", err
	}
	digest := sha256.Sum256(data)
	return manifest, hex.EncodeToString(digest[:]), nil
}

func runoffSameShape(left, right []int) bool {
	if len(left) != len(right) {
		return false
	}
	for i, value := range left {
		if value < 0 || value != right[i] {
			return false
		}
	}
	return true
}

func loadRunoffLayer(dir string, manifest runoffSourceManifest, name, dtype string, shape []int, units string) ([]byte, error) {
	spec, exists := manifest.Files[name]
	if !exists || spec.Dtype != dtype || spec.Units != units || !runoffSameShape(spec.Shape, shape) ||
		filepath.Base(name) != name {
		return nil, fmt.Errorf("runoff: invalid source layer metadata for %s", name)
	}
	size := int64(1)
	if dtype == "<i4" {
		size = 4
	} else if dtype == "<i8" || dtype == "<f8" {
		size = 8
	}
	for _, dimension := range shape {
		if dimension < 0 || (size > 0 && int64(dimension) > math.MaxInt64/size) {
			return nil, fmt.Errorf("runoff: source layer shape overflows")
		}
		size *= int64(dimension)
	}
	if size != spec.Bytes {
		return nil, fmt.Errorf("runoff: source layer byte metadata differs")
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)
	if int64(len(data)) != size || hex.EncodeToString(digest[:]) != spec.SHA256 {
		return nil, fmt.Errorf("runoff: source layer %s size/SHA differs", name)
	}
	return data, nil
}

func loadRunoffI8(dir string, manifest runoffSourceManifest, name string, shape []int) ([]int64, error) {
	data, err := loadRunoffLayer(dir, manifest, name, "<i8", shape, "")
	if err != nil {
		return nil, err
	}
	values := make([]int64, len(data)/8)
	for i := range values {
		values[i] = int64(binary.LittleEndian.Uint64(data[i*8:]))
	}
	return values, nil
}

func loadRunoffI4(dir string, manifest runoffSourceManifest, name string, shape []int, units string) ([]int32, error) {
	data, err := loadRunoffLayer(dir, manifest, name, "<i4", shape, units)
	if err != nil {
		return nil, err
	}
	values := make([]int32, len(data)/4)
	for i := range values {
		values[i] = int32(binary.LittleEndian.Uint32(data[i*4:]))
	}
	return values, nil
}

func loadRunoffF8(dir string, manifest runoffSourceManifest, name string, shape []int) ([]float64, error) {
	data, err := loadRunoffLayer(dir, manifest, name, "<f8", shape, "")
	if err != nil {
		return nil, err
	}
	values := make([]float64, len(data)/8)
	for i := range values {
		values[i] = math.Float64frombits(binary.LittleEndian.Uint64(data[i*8:]))
	}
	return values, nil
}
