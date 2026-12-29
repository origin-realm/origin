// Package wetstep couples already-paid ocean boundary receipts, pressure
// redistribution and temperature-gradient heat exchange on one proven wet
// graph. It is a new physical identity, not an old archive adapter.
package wetstep

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

type SupportClass uint8

const (
	CertifiedOpen SupportClass = iota + 1
	UnknownClosed
	UnderFixedShelf
)

// Source wet-node IDs are row indices of the point-graph node file. A
// fixed-shelf liquid support is appended separately in parent-cell order.
type Support struct {
	Cell, Part, SourceBasin int
	AreaM2                  int64
	Class                   SupportClass
	// Operational law, not source geometry. Only applies to same-node
	// modelled saline ice and liquid on the unconnected coastal footprint.
	LocalSnowLoad    bool `json:"-"`
	IcebergAfterSnow bool `json:"-"`
}

type Topology struct {
	sha       string
	gridCount int
	support   []Support
	faces     []freesurface.Face
	byCell    [][]int
}

func (g *Topology) SHA256() string              { return g.sha }
func (g *Topology) Nodes() []Support            { return slices.Clone(g.support) }
func (g *Topology) Faces() []freesurface.Face   { return slices.Clone(g.faces) }
func (g *Topology) NodesForCell(cell int) []int { return slices.Clone(g.byCell[cell]) }

type layer struct {
	Shape   []int
	DType   string
	Columns []string
	SHA256  string
}

type coastManifest struct {
	Schema string
	Source struct {
		JointSHA string `json:"joint_manifest_sha256"`
	}
	Levels map[string]struct {
		Rows            int
		Cols            int
		NodeCount       int `json:"node_count"`
		FaceCount       int `json:"face_count"`
		ActiveFaceCount int `json:"active_face_count"`
	}
	Files map[string]layer
}

// LoadTopology binds the independently generated 10′ point graph to the
// exact reconstructed whole-grid mask. An unknown component keeps its own
// water and atmospheric-contact support but cannot open a liquid edge.
func LoadTopology(dir string, grid model.Grid, jointSHA256 string) (*Topology, error) {
	if id, err := hex.DecodeString(jointSHA256); err != nil || len(id) != sha256.Size {
		return nil, fmt.Errorf("wet step: a verified joint-mask identity is required")
	}
	level := "five"
	if grid.Rows == 360 && grid.Cols == 720 {
		level = "half"
	} else if grid.Rows != 36 || grid.Cols != 72 {
		return nil, fmt.Errorf("wet step: unsupported real Earth mesh")
	}
	if len(grid.Cells) != grid.Rows*grid.Cols {
		return nil, fmt.Errorf("wet step: parent grid size mismatch")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var m coastManifest
	if err := json.Unmarshal(raw, &m); err != nil || m.Schema != "coast-point-graph/v1" || m.Source.JointSHA != jointSHA256 {
		return nil, fmt.Errorf("wet step: coast graph is not bound to the supplied joint mask")
	}
	l, ok := m.Levels[level]
	if !ok || l.Rows != grid.Rows || l.Cols != grid.Cols || l.NodeCount <= 0 || l.NodeCount > grid.Rows*grid.Cols*100 ||
		l.FaceCount < 0 || l.FaceCount > l.NodeCount*4 || l.ActiveFaceCount < 0 || l.ActiveFaceCount > l.FaceCount {
		return nil, fmt.Errorf("wet step: incompatible topology shape")
	}
	nodes, err := readLayer(dir, level+"_nodes.i8", m.Files, l.NodeCount,
		[]string{"cell", "row", "col", "local_component", "basin_id", "area_m2", "is_ocean"})
	if err != nil {
		return nil, err
	}
	faces, err := readLayer(dir, level+"_faces.i8", m.Files, l.FaceCount,
		[]string{"from_node", "to_node", "axis", "cyclic", "length_mm", "distance_mm", "source_segment_count", "active"})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	g := &Topology{sha: hex.EncodeToString(sum[:]), gridCount: len(grid.Cells),
		support: make([]Support, 0, l.NodeCount), faces: make([]freesurface.Face, 0, l.ActiveFaceCount), byCell: make([][]int, len(grid.Cells))}
	remaining := make([]int64, len(grid.Cells))
	for i, c := range grid.Cells {
		if !c.JointKnown || c.Row != i/grid.Cols || c.Col != i%grid.Cols || c.OpenSeaM2 < 0 || c.NonLandIceM2 < 0 ||
			c.OceanAreaM2() < 0 || c.OceanAreaM2() > c.AreaM2 || c.OpenSeaM2 != c.OceanAreaM2()-c.NonLandIceM2 {
			return nil, fmt.Errorf("wet step: invalid wet support for parent %d", i)
		}
		remaining[i] = c.OpenSeaM2
	}
	for idx := 0; idx < l.NodeCount; idx++ {
		n := nodes[idx*7 : idx*7+7]
		cell, row, col, part, basin, area, active := n[0], n[1], n[2], n[3], n[4], n[5], n[6]
		if cell < 0 || cell >= int64(len(grid.Cells)) || row != cell/int64(grid.Cols) || col != cell%int64(grid.Cols) ||
			part != int64(len(g.byCell[cell])) || basin < 0 || basin > math.MaxInt32 || area <= 0 || area > remaining[cell] || (active != 0 && active != 1) {
			return nil, fmt.Errorf("wet step: invalid coast node %d", idx)
		}
		remaining[cell] -= area
		class := UnknownClosed
		if active == 1 {
			class = CertifiedOpen
		}
		g.byCell[cell] = append(g.byCell[cell], idx)
		g.support = append(g.support, Support{Cell: int(cell), Part: int(part), SourceBasin: int(basin), AreaM2: area, Class: class})
	}
	for i, c := range grid.Cells {
		if remaining[i] != 0 {
			return nil, fmt.Errorf("wet step: coast support fails to cover parent %d", i)
		}
		if c.NonLandIceM2 > 0 {
			g.byCell[i] = append(g.byCell[i], len(g.support))
			g.support = append(g.support, Support{Cell: i, Part: -1, SourceBasin: -1 - i, AreaM2: c.NonLandIceM2, Class: UnderFixedShelf})
		}
	}
	for idx := 0; idx < l.FaceCount; idx++ {
		a := faces[idx*8 : idx*8+8]
		from, to, axis, cyclic, length, distance, segments, active := a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7]
		if from < 0 || from >= int64(l.NodeCount) || to < 0 || to >= int64(l.NodeCount) || from == to ||
			length <= 0 || distance <= 0 || segments <= 0 || (active != 0 && active != 1) || (cyclic != 0 && cyclic != 1) {
			return nil, fmt.Errorf("wet step: invalid coast face %d", idx)
		}
		p, q := g.support[from], g.support[to]
		if p.SourceBasin != q.SourceBasin || !adjacent(p.Cell, q.Cell, grid.Cols, axis, cyclic == 1) ||
			(active == 1) != (p.Class == CertifiedOpen && q.Class == CertifiedOpen) {
			return nil, fmt.Errorf("wet step: invalid shared edge or unauthorized opening at face %d", idx)
		}
		if active == 1 {
			g.faces = append(g.faces, freesurface.Face{From: int(from), To: int(to), WetLengthM: float64(length) / 1000, DistanceM: float64(distance) / 1000})
		}
	}
	if len(g.faces) != l.ActiveFaceCount {
		return nil, fmt.Errorf("wet step: graph activity count differs from manifest")
	}
	return g, nil
}

func adjacent(from, to, cols int, axis int64, cyclic bool) bool {
	switch axis {
	case 0:
		if from/cols != to/cols {
			return false
		}
		if cyclic {
			return from%cols == cols-1 && to%cols == 0
		}
		return to == from+1
	case 1:
		return !cyclic && to-from == cols
	default:
		return false
	}
}

func readLayer(dir, name string, files map[string]layer, rows int, columns []string) ([]int64, error) {
	file, ok := files[name]
	if !ok || file.DType != "<i8" || !slices.Equal(file.Shape, []int{rows, len(columns)}) || !slices.Equal(file.Columns, columns) {
		return nil, fmt.Errorf("wet step: unexpected table shape or units for %s", name)
	}
	path := filepath.Join(dir, name)
	info, err := os.Stat(path)
	bytes := rows * len(columns) * 8
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(bytes) {
		return nil, fmt.Errorf("wet step: wrong table size for %s", name)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(raw)
	if len(raw) != bytes || hex.EncodeToString(hash[:]) != file.SHA256 {
		return nil, fmt.Errorf("wet step: wrong table digest for %s", name)
	}
	out := make([]int64, bytes/8)
	for i := range out {
		out[i] = int64(binary.LittleEndian.Uint64(raw[i*8:]))
	}
	return out, nil
}

// WithLocalSnowLoad derives a local constitutive choice from the birth
// recipe. It neither proves a path to sea nor grants a wet face, calving,
// an exposed melt area, or any use of another support's thermal reserve.
func (g *Topology) WithLocalSnowLoad() *Topology {
	out := *g
	out.support = g.Nodes()
	for i := range out.support {
		out.support[i].LocalSnowLoad = out.support[i].Class == UnknownClosed
	}
	return &out
}

// WithIcebergAfterSnow allows only unclaimed heat from already certified
// open-water windows. Iceberg drift, wet geometry and snowfall are unchanged.
func (g *Topology) WithIcebergAfterSnow() *Topology {
	out := *g
	out.support = g.Nodes()
	for i := range out.support {
		out.support[i].IcebergAfterSnow = out.support[i].Class == CertifiedOpen
	}
	return &out
}
