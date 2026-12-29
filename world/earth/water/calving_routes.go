package water

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"

	"github.com/origin-realm/origin/world/earth/model"
)

// CalvingWetNode is one raw-connected wet component inside one model cell.
// IsOcean is permission supplied by the coast graph's checked ocean seeds;
// neither a lake nor an unidentified wet component is an ocean destination.
type CalvingWetNode struct {
	Cell, Row, Col, LocalComponent int
	BasinID                        int32
	AreaM2                         int64
	IsOcean                        bool
}

// CalvingWetFace is a coast-core face, indexed by Nodes rather than cells.
type CalvingWetFace struct {
	FromNode, ToNode                   int
	Axis, Cyclic                       int
	LengthMM, DistanceMM, SegmentCount int64
	Active                             bool
}

// CalvingTopology is the in-memory binding input. All source layers use the
// same south-to-north, longitude-periodic raw row-major grid. Class is 0 land
// ice, 1 bare land, 2 fixed floating shelf, 3 open wet. AreaM2 is the exact
// parent-locked support, not a newly calculated spherical sample area.
type CalvingTopology struct {
	Rows, Cols                   int
	Class                        []int8
	AreaM2, IceAreaM2, WetAreaM2 []int64
	WetBasin, WetNode            []int32
	Nodes                        []CalvingWetNode
	Faces                        []CalvingWetFace
	SourceSHA256                 string
}

type CalvingClassDiagnostics struct {
	SourceCells, RoutedCells, BlockedCells, MultiComponentCells int
	SourceAreaM2, RoutedAreaM2, BlockedAreaM2, AreaResidualM2   int64
}

type CalvingRouteDiagnostics struct {
	RawRows, RawCols, LandComponents, ShelfComponents       int
	EligibleOceanCells, BlockedWetCells                     int
	ActiveSourceFaces, ExcludedActiveFaces, BoundDriftFaces int
	TransportReceiverCells, IsolatedOceanCells              int
	UniqueCoastRoutedAreaM2                                 [2]int64
	ActiveOceanAreaM2, UnknownOpenAreaM2                    int64
	EligibleOceanAreaM2, BlockedWetAreaM2                   int64
	TransportReceiverAreaM2, IsolatedOceanAreaM2            int64
	RawClassAreaM2, GridClassAreaM2, AreaResidualM2         [4]int64
	Land, Shelf                                             CalvingClassDiagnostics
}

// CalvingRoutes contains exactly one proved receiving model-cell index per
// source/type, or -1. A destination cell with multiple raw wet components is
// excluded even if they belong to the same global ocean: a shared iceberg
// stock must not silently join separate local waters. Likewise, a source/type
// containing multiple ice components is blocked rather than pooling them.
//
// This is an author-defined routing closure, not measured glacier motion.
// Paths are same-class four-neighbor raw ice paths, never land-ice/shelf
// shortcuts. Among valid outlets, each raw ice point selects the shortest
// path; equal-length paths prefer larger receiving area, then lower cell ID.
// A model source chooses its minimum raw distance, then greatest point count,
// then exact source support area, then the same receiving-area/ID tie break.
type CalvingRoutes struct {
	Land, Shelf                              []int
	SourceSHA256, CoastSHA256, SupportSHA256 string
	Diagnostics                              CalvingRouteDiagnostics
	Drift                                    *IcebergDrift
}

// LoadCalvingRoutes binds the two SHA-checked manifests and their required
// layers. It deliberately does not use optional precomputed ice-to-open
// edges to bypass source topology or receiving-cell ambiguity checks.
func LoadCalvingRoutes(coastDir, supportDir string, grid model.Grid) (CalvingRoutes, error) {
	source, coreSHA, supportSHA, err := loadCalvingTopology(coastDir, supportDir, grid)
	if err != nil {
		return CalvingRoutes{}, err
	}
	routes, err := BuildCalvingRoutes(source, grid)
	if err != nil {
		return CalvingRoutes{}, err
	}
	routes.CoastSHA256, routes.SupportSHA256 = coreSHA, supportSHA
	return routes, nil
}

func loadCalvingTopology(coastDir, supportDir string, grid model.Grid) (CalvingTopology, string, string, error) {
	core, coreSHA, err := readCalvingManifest(coastDir)
	if err != nil {
		return CalvingTopology{}, "", "", err
	}
	support, supportSHA, err := readCalvingManifest(supportDir)
	if err != nil {
		return CalvingTopology{}, "", "", err
	}
	if core.Schema != "coast-point-graph/v1" || support.Schema != "coast-ice-support/v1" ||
		support.CoreSHA256 != coreSHA || support.JointSHA256 != core.Source.JointSHA256 ||
		support.SourceSHA256 != core.Source.SHA256 || !sameRouteShape(core.Geometry.SourceShape, support.SourceShape) {
		return CalvingTopology{}, "", "", fmt.Errorf("water: incompatible calving source manifests")
	}
	if len(support.SourceShape) != 2 {
		return CalvingTopology{}, "", "", fmt.Errorf("water: missing raw calving shape")
	}
	level := ""
	for name, candidate := range core.Levels {
		if candidate.Rows == grid.Rows && candidate.Cols == grid.Cols {
			if level != "" || filepath.Base(name) != name {
				return CalvingTopology{}, "", "", fmt.Errorf("water: ambiguous or invalid coast level")
			}
			level = name
		}
	}
	if level == "" {
		return CalvingTopology{}, "", "", fmt.Errorf("water: coast graph does not contain the requested grid")
	}
	rawShape := support.SourceShape
	classBytes, err := readCalvingLayer(supportDir, support, "source_class.i1", "|i1", rawShape)
	if err != nil {
		return CalvingTopology{}, "", "", err
	}
	class := make([]int8, len(classBytes))
	for i, value := range classBytes {
		class[i] = int8(value)
	}
	area, err := readCalvingI8(supportDir, support, "source_area_m2.i8", rawShape)
	if err != nil {
		return CalvingTopology{}, "", "", err
	}
	iceArea, err := readCalvingI8(supportDir, support, "source_ice_area_m2.i8", rawShape)
	if err != nil {
		return CalvingTopology{}, "", "", err
	}
	wetArea, err := readCalvingI8(coastDir, core, "source_point_area.i8", rawShape)
	if err != nil {
		return CalvingTopology{}, "", "", err
	}
	basin, err := readCalvingI4(coastDir, core, "source_basin.i4", rawShape)
	if err != nil {
		return CalvingTopology{}, "", "", err
	}
	mapping, err := readCalvingI4(coastDir, core, level+"_source_node.i4", rawShape)
	if err != nil {
		return CalvingTopology{}, "", "", err
	}
	nodeInfo, ok := core.Files[level+"_nodes.i8"]
	if !ok || len(nodeInfo.Shape) != 2 || nodeInfo.Shape[1] != 7 {
		return CalvingTopology{}, "", "", fmt.Errorf("water: invalid calving wet-node table")
	}
	nodeValues, err := readCalvingI8(coastDir, core, level+"_nodes.i8", nodeInfo.Shape)
	if err != nil {
		return CalvingTopology{}, "", "", err
	}
	nodes := make([]CalvingWetNode, nodeInfo.Shape[0])
	for i := range nodes {
		v := nodeValues[i*7 : i*7+7]
		if v[0] < 0 || v[0] > math.MaxInt32 || v[1] < 0 || v[1] > math.MaxInt32 ||
			v[2] < 0 || v[2] > math.MaxInt32 || v[3] < 0 || v[3] > math.MaxInt32 ||
			v[4] < 0 || v[4] > math.MaxInt32 || (v[6] != 0 && v[6] != 1) {
			return CalvingTopology{}, "", "", fmt.Errorf("water: invalid calving wet-node values")
		}
		nodes[i] = CalvingWetNode{
			Cell: int(v[0]), Row: int(v[1]), Col: int(v[2]), LocalComponent: int(v[3]),
			BasinID: int32(v[4]), AreaM2: v[5], IsOcean: v[6] == 1,
		}
	}
	faceInfo, ok := core.Files[level+"_faces.i8"]
	if !ok || len(faceInfo.Shape) != 2 || faceInfo.Shape[1] != 8 {
		return CalvingTopology{}, "", "", fmt.Errorf("water: invalid calving wet-face table")
	}
	faceValues, err := readCalvingI8(coastDir, core, level+"_faces.i8", faceInfo.Shape)
	if err != nil {
		return CalvingTopology{}, "", "", err
	}
	faces := make([]CalvingWetFace, faceInfo.Shape[0])
	for i := range faces {
		v := faceValues[i*8 : i*8+8]
		if v[0] < 0 || v[0] > math.MaxInt32 || v[1] < 0 || v[1] > math.MaxInt32 ||
			(v[2] != 0 && v[2] != 1) || (v[3] != 0 && v[3] != 1) || (v[7] != 0 && v[7] != 1) {
			return CalvingTopology{}, "", "", fmt.Errorf("water: invalid calving wet-face values")
		}
		faces[i] = CalvingWetFace{
			FromNode: int(v[0]), ToNode: int(v[1]), Axis: int(v[2]), Cyclic: int(v[3]),
			LengthMM: v[4], DistanceMM: v[5], SegmentCount: v[6], Active: v[7] == 1,
		}
	}
	fingerprint := sha256.Sum256([]byte(fmt.Sprintf("calving-route-binding/v1\n%s\n%s\n%d,%d\n", coreSHA, supportSHA, grid.Rows, grid.Cols)))
	return CalvingTopology{
		Rows: rawShape[0], Cols: rawShape[1], Class: class, AreaM2: area,
		IceAreaM2: iceArea, WetAreaM2: wetArea, WetBasin: basin, WetNode: mapping,
		Nodes: nodes, Faces: faces, SourceSHA256: hex.EncodeToString(fingerprint[:]),
	}, coreSHA, supportSHA, nil
}

// BuildCalvingRoutes is the independently testable, file-free entry point.
// It validates each source layer against the exact joint areas on grid.Cells.
func BuildCalvingRoutes(source CalvingTopology, grid model.Grid) (CalvingRoutes, error) {
	parent, eligible, diagnostic, err := validateCalvingTopology(source, grid)
	if err != nil {
		return CalvingRoutes{}, err
	}
	component, counts := labelCalvingIce(source)
	diagnostic.LandComponents, diagnostic.ShelfComponents = counts[0], counts[1]
	drift, err := bindCalvingDrift(source, grid, eligible, &diagnostic)
	if err != nil {
		return CalvingRoutes{}, err
	}
	n := len(grid.Cells)
	sourceComponents := [2][]int32{make([]int32, n), make([]int32, n)}
	for kind := range sourceComponents {
		for i := range sourceComponents[kind] {
			sourceComponents[kind][i] = -1
		}
	}
	for i, kind := range source.Class {
		if (kind != 0 && kind != 2) || source.IceAreaM2[i] == 0 {
			continue
		}
		slot := &sourceComponents[kind/2][parent[i]]
		if *slot == -1 {
			*slot = component[i]
		} else if *slot != component[i] {
			*slot = -2
		}
	}
	rawTarget, _ := nearestCalvingOutlets(source, parent, eligible)
	rawRouted := [2][]bool{make([]bool, n), make([]bool, n)}
	for i, kind := range source.Class {
		if (kind == 0 || kind == 2) && source.IceAreaM2[i] > 0 && rawTarget[i] >= 0 &&
			sourceComponents[kind/2][parent[i]] >= 0 {
			rawRouted[kind/2][parent[i]] = true
		}
	}
	receivers := make([]bool, n)
	for i := range receivers {
		receivers[i] = eligible[i] && drift.exit[i]
		if receivers[i] {
			diagnostic.TransportReceiverCells++
			diagnostic.TransportReceiverAreaM2 += grid.Cells[i].OpenSeaM2
		} else if eligible[i] {
			diagnostic.IsolatedOceanCells++
			diagnostic.IsolatedOceanAreaM2 += grid.Cells[i].OpenSeaM2
		}
		for kind := range rawRouted {
			if rawRouted[kind][i] {
				area := grid.Cells[i].LandIceM2
				if kind == 1 {
					area = grid.Cells[i].NonLandIceM2
				}
				diagnostic.UniqueCoastRoutedAreaM2[kind] += area
			}
		}
	}
	target, distance := nearestCalvingOutlets(source, parent, receivers)
	routes := CalvingRoutes{Land: make([]int, n), Shelf: make([]int, n), SourceSHA256: source.SourceSHA256, Diagnostics: diagnostic, Drift: drift}
	for i := range routes.Land {
		routes.Land[i], routes.Shelf[i] = -1, -1
	}
	choices := [2][]calvingChoice{make([]calvingChoice, n), make([]calvingChoice, n)}
	for i, rawKind := range source.Class {
		if (rawKind != 0 && rawKind != 2) || source.IceAreaM2[i] == 0 || target[i] < 0 {
			continue
		}
		kind, cell := int(rawKind/2), parent[i]
		if sourceComponents[kind][cell] < 0 {
			continue
		}
		choices[kind][cell].vote(int(target[i]), distance[i], source.IceAreaM2[i])
	}
	for kind, output := range [][]int{routes.Land, routes.Shelf} {
		diag := &routes.Diagnostics.Land
		if kind == 1 {
			diag = &routes.Diagnostics.Shelf
		}
		for cell := range output {
			area := grid.Cells[cell].LandIceM2
			if kind == 1 {
				area = grid.Cells[cell].NonLandIceM2
			}
			if area == 0 {
				continue
			}
			diag.SourceCells++
			diag.SourceAreaM2 += area
			if sourceComponents[kind][cell] == -2 {
				diag.MultiComponentCells++
			}
			output[cell] = choices[kind][cell].winner(grid)
			if output[cell] < 0 {
				diag.BlockedCells++
				diag.BlockedAreaM2 += area
			} else {
				diag.RoutedCells++
				diag.RoutedAreaM2 += area
			}
		}
		diag.AreaResidualM2 = diag.SourceAreaM2 - diag.RoutedAreaM2 - diag.BlockedAreaM2
	}
	return routes, nil
}

func bindCalvingDrift(source CalvingTopology, grid model.Grid, eligible []bool, diagnostic *CalvingRouteDiagnostics) (*IcebergDrift, error) {
	cells := make([]IcebergWetCell, len(grid.Cells))
	for i, cell := range grid.Cells {
		cells[i] = IcebergWetCell{CellAreaM2: cell.AreaM2, BasinID: -1}
	}
	for _, node := range source.Nodes {
		if eligible[node.Cell] {
			cells[node.Cell] = IcebergWetCell{
				CellAreaM2: grid.Cells[node.Cell].AreaM2, OpenAreaM2: node.AreaM2,
				BasinID: int(node.BasinID), Active: true,
			}
		}
	}
	combined := make(map[[2]int]IcebergWetFace)
	for _, face := range source.Faces {
		fromNode, toNode, err := calvingFaceNodes(source, grid, face)
		if err != nil {
			return nil, err
		}
		if !face.Active {
			continue
		}
		diagnostic.ActiveSourceFaces++
		a, b := fromNode.Cell, toNode.Cell
		if !eligible[a] || !eligible[b] || fromNode.BasinID != toNode.BasinID {
			diagnostic.ExcludedActiveFaces++
			continue
		}
		if a > b {
			a, b = b, a
		}
		key := [2]int{a, b}
		if previous, ok := combined[key]; ok {
			if previous.DistanceMM != face.DistanceMM || previous.LengthMM > math.MaxInt64-face.LengthMM {
				return nil, fmt.Errorf("water: incompatible geometry while merging iceberg face segments")
			}
			previous.LengthMM += face.LengthMM
			combined[key] = previous
		} else {
			combined[key] = IcebergWetFace{From: a, To: b, LengthMM: face.LengthMM, DistanceMM: face.DistanceMM}
		}
	}
	faces := make([]IcebergWetFace, 0, len(combined))
	for _, face := range combined {
		faces = append(faces, face)
	}
	diagnostic.BoundDriftFaces = len(faces)
	return NewIcebergDrift(cells, faces)
}

func calvingFaceNodes(source CalvingTopology, grid model.Grid, face CalvingWetFace) (CalvingWetNode, CalvingWetNode, error) {
	if face.FromNode < 0 || face.ToNode < 0 || face.FromNode >= len(source.Nodes) ||
		face.ToNode >= len(source.Nodes) || face.FromNode == face.ToNode ||
		face.Axis < 0 || face.Axis > 1 || face.Cyclic < 0 || face.Cyclic > 1 ||
		face.LengthMM <= 0 || face.DistanceMM <= 0 || face.SegmentCount <= 0 {
		return CalvingWetNode{}, CalvingWetNode{}, fmt.Errorf("water: invalid proved iceberg face")
	}
	from, to := source.Nodes[face.FromNode], source.Nodes[face.ToNode]
	if from.Cell == to.Cell || face.Active != (from.IsOcean && to.IsOcean) {
		return CalvingWetNode{}, CalvingWetNode{}, fmt.Errorf("water: inconsistent proved iceberg face")
	}
	fromCell, toCell := grid.Cells[from.Cell], grid.Cells[to.Cell]
	validGeometry := face.Axis == 0 && fromCell.Row == toCell.Row &&
		((face.Cyclic == 0 && toCell.Col == fromCell.Col+1) ||
			(face.Cyclic == 1 && fromCell.Col == grid.Cols-1 && toCell.Col == 0))
	validGeometry = validGeometry || (face.Axis == 1 && face.Cyclic == 0 &&
		fromCell.Col == toCell.Col && toCell.Row == fromCell.Row+1)
	if !validGeometry {
		return CalvingWetNode{}, CalvingWetNode{}, fmt.Errorf("water: iceberg face does not follow a proved grid boundary")
	}
	return from, to, nil
}

func validateCalvingTopology(source CalvingTopology, grid model.Grid) ([]int, []bool, CalvingRouteDiagnostics, error) {
	d := CalvingRouteDiagnostics{RawRows: source.Rows, RawCols: source.Cols}
	fail := func(reason string) ([]int, []bool, CalvingRouteDiagnostics, error) {
		return nil, nil, d, fmt.Errorf("water: invalid calving topology: %s", reason)
	}
	if source.Rows <= 0 || source.Cols < 2 || source.Rows > math.MaxInt32/source.Cols ||
		grid.Rows <= 0 || grid.Cols <= 0 || grid.Rows > math.MaxInt32/grid.Cols ||
		source.Rows%grid.Rows != 0 || source.Cols%grid.Cols != 0 || len(grid.Cells) != grid.Rows*grid.Cols {
		return fail("shape or grid")
	}
	rawCount := source.Rows * source.Cols
	if len(source.Class) != rawCount || len(source.AreaM2) != rawCount || len(source.IceAreaM2) != rawCount ||
		len(source.WetAreaM2) != rawCount || len(source.WetBasin) != rawCount || len(source.WetNode) != rawCount {
		return fail("layer lengths")
	}
	sums := make([][4]int64, len(grid.Cells))
	parent := make([]int, rawCount)
	nodeSums := make([]int64, len(source.Nodes))
	nodeCount := make([]int, len(grid.Cells))
	eligible := make([]bool, len(grid.Cells))
	for i, cell := range grid.Cells {
		areas := [4]int64{cell.LandIceM2, cell.LandNoIceM2, cell.NonLandIceM2, cell.OpenSeaM2}
		if !cell.JointKnown || cell.Row != i/grid.Cols || cell.Col != i%grid.Cols || cell.AreaM2 <= 0 {
			return fail("unbound joint cell")
		}
		var sum int64
		for kind, area := range areas {
			if area < 0 || area > cell.AreaM2-sum || d.GridClassAreaM2[kind] > math.MaxInt64-area {
				return fail("joint area range")
			}
			sum += area
			d.GridClassAreaM2[kind] += area
		}
		if sum != cell.AreaM2 {
			return fail("joint cell residual")
		}
	}
	for _, node := range source.Nodes {
		if node.Cell < 0 || node.Cell >= len(grid.Cells) || node.Row != node.Cell/grid.Cols ||
			node.Col != node.Cell%grid.Cols || node.LocalComponent < 0 || node.BasinID < 0 || node.AreaM2 <= 0 {
			return fail("wet node metadata")
		}
		nodeCount[node.Cell]++
		eligible[node.Cell] = node.IsOcean
	}
	rowGroup, colGroup := source.Rows/grid.Rows, source.Cols/grid.Cols
	for i, kind := range source.Class {
		if kind < 0 || kind > 3 || source.AreaM2[i] < 0 {
			return fail("source class or area")
		}
		cell := (i/source.Cols)/rowGroup*grid.Cols + (i%source.Cols)/colGroup
		parent[i] = cell
		if source.AreaM2[i] > grid.Cells[cell].AreaM2-sums[cell][kind] ||
			d.RawClassAreaM2[kind] > math.MaxInt64-source.AreaM2[i] {
			return fail("source support overflow")
		}
		sums[cell][kind] += source.AreaM2[i]
		d.RawClassAreaM2[kind] += source.AreaM2[i]
		wantIce, wantWet := int64(0), int64(0)
		if kind == 0 || kind == 2 {
			wantIce = source.AreaM2[i]
		}
		if kind == 3 {
			wantWet = source.AreaM2[i]
		}
		if source.IceAreaM2[i] != wantIce || source.WetAreaM2[i] != wantWet {
			return fail("ice/wet domain support mismatch")
		}
		nodeID := source.WetNode[i]
		if kind != 3 {
			if nodeID != -1 || source.WetBasin[i] != -1 {
				return fail("wet node outside open class")
			}
			continue
		}
		if nodeID < 0 || int(nodeID) >= len(source.Nodes) ||
			source.Nodes[nodeID].Cell != cell || source.Nodes[nodeID].BasinID != source.WetBasin[i] ||
			source.AreaM2[i] > source.Nodes[nodeID].AreaM2-nodeSums[nodeID] {
			return fail("raw wet-node binding")
		}
		nodeSums[nodeID] += source.AreaM2[i]
	}
	for i, cell := range grid.Cells {
		expected := [4]int64{cell.LandIceM2, cell.LandNoIceM2, cell.NonLandIceM2, cell.OpenSeaM2}
		if sums[i] != expected {
			return fail("raw/joint class area residual")
		}
		eligible[i] = nodeCount[i] == 1 && eligible[i] && cell.OpenSeaM2 > 0
		if eligible[i] {
			d.EligibleOceanCells++
			d.EligibleOceanAreaM2 += cell.OpenSeaM2
		} else if cell.OpenSeaM2 > 0 {
			d.BlockedWetCells++
			d.BlockedWetAreaM2 += cell.OpenSeaM2
		}
	}
	for i, node := range source.Nodes {
		if nodeSums[i] != node.AreaM2 {
			return fail("wet-node area residual")
		}
		if node.IsOcean {
			d.ActiveOceanAreaM2 += node.AreaM2
		} else {
			d.UnknownOpenAreaM2 += node.AreaM2
		}
	}
	if err := validateCalvingWetComponents(source, parent); err != nil {
		return nil, nil, d, err
	}
	for kind := range d.AreaResidualM2 {
		d.AreaResidualM2[kind] = d.RawClassAreaM2[kind] - d.GridClassAreaM2[kind]
	}
	return parent, eligible, d, nil
}

func validateCalvingWetComponents(source CalvingTopology, parent []int) error {
	seen := make([]bool, len(source.Class))
	nodeComponents := make([]int, len(source.Nodes))
	queue := make([]int, 0)
	for start, kind := range source.Class {
		if kind != 3 || seen[start] {
			continue
		}
		id, cell := source.WetNode[start], parent[start]
		nodeComponents[id]++
		if nodeComponents[id] != 1 {
			return fmt.Errorf("water: one wet node merges disconnected source waters")
		}
		queue = append(queue[:0], start)
		seen[start] = true
		for head := 0; head < len(queue); head++ {
			for _, next := range calvingNeighbors(queue[head], source.Rows, source.Cols) {
				if next < 0 || source.Class[next] != 3 || parent[next] != cell {
					continue
				}
				if source.WetNode[next] != id {
					return fmt.Errorf("water: connected source water split into multiple wet nodes")
				}
				if !seen[next] {
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
	}
	return nil
}

func labelCalvingIce(source CalvingTopology) ([]int32, [2]int) {
	component := make([]int32, len(source.Class))
	for i := range component {
		component[i] = -1
	}
	queue := make([]int, 0)
	var counts [2]int
	var id int32
	for start, kind := range source.Class {
		if (kind != 0 && kind != 2) || component[start] >= 0 {
			continue
		}
		counts[kind/2]++
		component[start] = id
		queue = append(queue[:0], start)
		for head := 0; head < len(queue); head++ {
			for _, next := range calvingNeighbors(queue[head], source.Rows, source.Cols) {
				if next >= 0 && source.Class[next] == kind && component[next] < 0 {
					component[next] = id
					queue = append(queue, next)
				}
			}
		}
		id++
	}
	return component, counts
}

func nearestCalvingOutlets(source CalvingTopology, parent []int, eligible []bool) ([]int32, []int32) {
	type seed struct{ point, target int }
	seeds := make([]seed, 0)
	receivingArea := make([]int64, len(eligible))
	for _, node := range source.Nodes {
		if eligible[node.Cell] {
			receivingArea[node.Cell] = node.AreaM2
		}
	}
	for i, kind := range source.Class {
		if kind != 0 && kind != 2 {
			continue
		}
		winner := -1
		for _, next := range calvingNeighbors(i, source.Rows, source.Cols) {
			if next < 0 || source.Class[next] != 3 || !eligible[parent[next]] {
				continue
			}
			target := parent[next]
			if winner < 0 || receivingArea[target] > receivingArea[winner] ||
				(receivingArea[target] == receivingArea[winner] && target < winner) {
				winner = target
			}
		}
		if winner >= 0 {
			seeds = append(seeds, seed{point: i, target: winner})
		}
	}
	sort.Slice(seeds, func(i, j int) bool {
		a, b := seeds[i], seeds[j]
		if receivingArea[a.target] != receivingArea[b.target] {
			return receivingArea[a.target] > receivingArea[b.target]
		}
		if a.target != b.target {
			return a.target < b.target
		}
		return a.point < b.point
	})
	target, distance := make([]int32, len(source.Class)), make([]int32, len(source.Class))
	for i := range target {
		target[i] = -1
	}
	queue := make([]int, 0)
	for _, seed := range seeds {
		target[seed.point] = int32(seed.target)
		queue = append(queue, seed.point)
	}
	// FIFO maintains whole distance layers and the initial receiver priority
	// within each layer, so equal-distance choices are traversal-independent.
	for head := 0; head < len(queue); head++ {
		point := queue[head]
		for _, next := range calvingNeighbors(point, source.Rows, source.Cols) {
			if next >= 0 && source.Class[next] == source.Class[point] && target[next] < 0 {
				target[next] = target[point]
				distance[next] = distance[point] + 1
				queue = append(queue, next)
			}
		}
	}
	return target, distance
}

func calvingNeighbors(point, rows, cols int) [4]int {
	row, col := point/cols, point%cols
	neighbors := [4]int{row*cols + (col+1)%cols, -1, row*cols + (col+cols-1)%cols, -1}
	if row+1 < rows {
		neighbors[1] = point + cols
	}
	if row > 0 {
		neighbors[3] = point - cols
	}
	return neighbors
}

type calvingVote struct {
	Count  int
	AreaM2 int64
}

type calvingChoice struct {
	distance int32
	votes    map[int]calvingVote
}

func (choice *calvingChoice) vote(target int, distance int32, area int64) {
	if choice.votes == nil || distance < choice.distance {
		choice.distance, choice.votes = distance, make(map[int]calvingVote)
	}
	if distance != choice.distance {
		return
	}
	vote := choice.votes[target]
	vote.Count++
	vote.AreaM2 += area
	choice.votes[target] = vote
}

func (choice calvingChoice) winner(grid model.Grid) int {
	winner := -1
	var best calvingVote
	for target, vote := range choice.votes {
		if winner < 0 || vote.Count > best.Count ||
			(vote.Count == best.Count && vote.AreaM2 > best.AreaM2) ||
			(vote == best && grid.Cells[target].OpenSeaM2 > grid.Cells[winner].OpenSeaM2) ||
			(vote == best && grid.Cells[target].OpenSeaM2 == grid.Cells[winner].OpenSeaM2 && target < winner) {
			winner, best = target, vote
		}
	}
	return winner
}

type calvingFileSpec struct {
	Shape  []int  `json:"shape"`
	Dtype  string `json:"dtype"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type calvingManifest struct {
	Schema       string `json:"schema"`
	CoreSHA256   string `json:"core_manifest_sha256"`
	JointSHA256  string `json:"joint_manifest_sha256"`
	SourceSHA256 string `json:"source_sha256"`
	SourceShape  []int  `json:"source_shape"`
	Source       struct {
		JointSHA256 string `json:"joint_manifest_sha256"`
		SHA256      string `json:"sha256"`
	} `json:"source"`
	Geometry struct {
		SourceShape []int `json:"source_shape"`
	} `json:"geometry"`
	Levels map[string]struct {
		Rows int `json:"rows"`
		Cols int `json:"cols"`
	} `json:"levels"`
	Files map[string]calvingFileSpec `json:"files"`
}

func readCalvingManifest(dir string) (calvingManifest, string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return calvingManifest{}, "", err
	}
	var manifest calvingManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return calvingManifest{}, "", err
	}
	digest := sha256.Sum256(data)
	return manifest, hex.EncodeToString(digest[:]), nil
}

func sameRouteShape(left, right []int) bool {
	if len(left) != len(right) {
		return false
	}
	for i, value := range left {
		if value != right[i] || value < 0 {
			return false
		}
	}
	return true
}

func readCalvingLayer(dir string, manifest calvingManifest, name, dtype string, shape []int) ([]byte, error) {
	spec, ok := manifest.Files[name]
	if !ok || spec.Dtype != dtype || !sameRouteShape(spec.Shape, shape) || filepath.Base(name) != name {
		return nil, fmt.Errorf("water: calving layer %s has incompatible metadata", name)
	}
	bytesPerValue := int64(1)
	if dtype == "<i4" {
		bytesPerValue = 4
	} else if dtype == "<i8" {
		bytesPerValue = 8
	}
	size := bytesPerValue
	for _, dimension := range shape {
		if dimension < 0 || (size > 0 && int64(dimension) > math.MaxInt64/size) {
			return nil, fmt.Errorf("water: calving layer %s shape overflows", name)
		}
		size *= int64(dimension)
	}
	if spec.Bytes != size {
		return nil, fmt.Errorf("water: calving layer %s byte count differs", name)
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)
	if int64(len(data)) != size || hex.EncodeToString(digest[:]) != spec.SHA256 {
		return nil, fmt.Errorf("water: calving layer %s size or SHA differs", name)
	}
	return data, nil
}

func readCalvingI8(dir string, manifest calvingManifest, name string, shape []int) ([]int64, error) {
	data, err := readCalvingLayer(dir, manifest, name, "<i8", shape)
	if err != nil {
		return nil, err
	}
	values := make([]int64, len(data)/8)
	for i := range values {
		values[i] = int64(binary.LittleEndian.Uint64(data[i*8:]))
	}
	return values, nil
}

func readCalvingI4(dir string, manifest calvingManifest, name string, shape []int) ([]int32, error) {
	data, err := readCalvingLayer(dir, manifest, name, "<i4", shape)
	if err != nil {
		return nil, err
	}
	values := make([]int32, len(data)/4)
	for i := range values {
		values[i] = int32(binary.LittleEndian.Uint32(data[i*4:]))
	}
	return values, nil
}
