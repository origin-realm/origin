// Package freesurface redistributes liquid freshwater-equivalent mass and
// its sensible enthalpy along a fixed, independently certified wet graph.
// It is an overdamped pressure-head approximation, not an ocean circulation
// model. It does not implement precipitation, evaporation, land routing,
// phase changes, physical sea cliffs, or vertical modes.
package freesurface

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	StateVersion           = "origin.earth.free-surface.overdamped0C/1"
	FreshwaterDensityKgM3  = 1000
	EffectiveDepthM        = 50
	SensibleReferenceMK    = 273_150
	SensibleCpJPerKgK      = 4089.75 // Match the old 1025*3990*50 J/(m² K) at 50,000 kg_FE/m².
	ReferenceLinearDragMPS = 3e-4

	gravity = 9.80665
	// g*H²/r follows from g∇η + (r/H)u = 0 and Q = H*L*u.
	// r is the NOAA ROMS tutorial's linear-bottom-drag case selection,
	// not an LGM fit or a claim that sea-floor drag acts at 50 m globally.
	// https://www.govinfo.gov/content/pkg/GOVPUB-I-4d0ce32f32f5032059d7d85bcd701b12/pdf/GOVPUB-I-4d0ce32f32f5032059d7d85bcd701b12.pdf#page=108
	HydraulicDiffusivityM2S = gravity * EffectiveDepthM * EffectiveDepthM / ReferenceLinearDragMPS
)

// A Node is one local wet component, not necessarily the whole geographic
// cell. A closed or unclassified water body retains its state but cannot
// connect to an ocean face. Basin identifies open connected components,
// not a claim to identify every lake and sill in the reconstruction.
type Node struct {
	AreaM2          int64
	ReferenceLoadKg int64
	Basin           int
	OpenOcean       bool
}

// A Face is an independently certified open wet segment aggregate and its
// center separation. From/To order determines the positive direction of
// output receipts and is part of the mesh identity.
type Face struct {
	From, To              int
	WetLengthM, DistanceM float64
	// An extra, independently certified subgrid channel may connect
	// distinct wet components even within the same geographic cell.
	// Its evidence belongs to the alternative graph manifest. A base
	// point face has no measured depth and leaves both fields zero.
	ChannelEvidenceID string
	SillWetDepthM     float64
}

type NodeState struct {
	LiquidKg        int64
	FloatingKg      int64       // Only the actual buoyant load; never fixed ice or snow.
	LiquidSensibleJ model.WideJ // Relative to liquid water at 273.15 K; may be negative.
}

type State struct {
	GraphSHA256 string // Binds the topology, face order, and constitutive law.
	Nodes       []NodeState
	// Same order as Faces, signed in (-1,1). A quantization residual is not
	// stored water. Capacity-denied whole kilograms are not carried forward.
	FaceRemainderKg []float64
}

type Transfer struct {
	From, To              int
	RequestedLiquidKg     int64       // Whole-kg pressure request, signed in face direction.
	LiquidKg              int64       // Signed in the face direction.
	LiquidSensibleJ       model.WideJ // Signed independently; enthalpy may be negative.
	RequestedVolumeM3PerS float64     // Pressure solution before whole-kg settlement.
	AppliedVolumeM3PerS   float64
	DonorLimited          bool
	DonorLimitedKg        int64 // Nonnegative whole kg denied by finite liquid inventory.
}

type Result struct {
	State                 State
	Faces                 []Transfer
	HeadM                 []float64 // Recomputed from completed integer inventories.
	PressureIterations    int
	PressureResidualM     float64
	MaxSettlementHeadGapM float64 // Pressure-solution vs actual head, including donor limits.
}

type wetFace struct {
	Face
	conductance float64 // m²/s
}

type Solver struct {
	nodes            []Node
	faces            []wetFace
	graphSHA256      string
	relativeResidual float64
	// Per-node face-sequence index for an exact, deterministic donor split.
	edges [][]int
}

// New copies the graph. It rejects repeated faces and any attempt to connect
// a closed node or to cross a basin boundary. The caller supplies the separate
// geographic proof that a wet shared edge actually exists.
func New(nodes []Node, faces []Face) (*Solver, error) {
	return NewBound(nodes, faces, "")
}

// NewBound binds the state to a certified topology's manifest SHA. A derived
// graph with documented strait/basin corrections uses its own manifest SHA
// and corrected node connectivity. It is never overlaid on a saved base-graph
// state. The solver does not infer openings or turn provenance text into edges.
func NewBound(nodes []Node, faces []Face, topologyManifestSHA string) (*Solver, error) {
	return newBound(nodes, faces, topologyManifestSHA, 1e-11)
}

// NewBoundWithTightPressure keeps the same physical graph but tightens the
// numerical stopping rule. The caller must pin the recipe in the world identity.
func NewBoundWithTightPressure(nodes []Node, faces []Face, topologyManifestSHA string) (*Solver, error) {
	return newBound(nodes, faces, topologyManifestSHA, 1e-13)
}

func newBound(nodes []Node, faces []Face, topologyManifestSHA string, relativeResidual float64) (*Solver, error) {
	if topologyManifestSHA != "" {
		hash, err := hex.DecodeString(topologyManifestSHA)
		if err != nil || len(hash) != sha256.Size {
			return nil, fmt.Errorf("free surface: invalid topology manifest SHA256")
		}
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("free surface: missing wet nodes")
	}
	s := &Solver{nodes: slices.Clone(nodes), faces: make([]wetFace, len(faces)), edges: make([][]int, len(nodes)), relativeResidual: relativeResidual}
	for i, n := range nodes {
		if n.AreaM2 <= 0 || n.ReferenceLoadKg < 0 || (n.OpenOcean && n.Basin < 0) {
			return nil, fmt.Errorf("free surface: invalid node %d", i)
		}
	}
	seen := make(map[[2]int]struct{}, len(faces))
	for i, f := range faces {
		key := [2]int{min(f.From, f.To), max(f.From, f.To)}
		if key[0] < 0 || key[0] == key[1] || key[1] >= len(nodes) ||
			f.WetLengthM <= 0 || f.DistanceM <= 0 || !finite(f.WetLengthM) || !finite(f.DistanceM) {
			return nil, fmt.Errorf("free surface: invalid face %d", i)
		}
		from, to := nodes[f.From], nodes[f.To]
		if !from.OpenOcean || !to.OpenOcean || from.Basin != to.Basin {
			return nil, fmt.Errorf("free surface: face %d connects closed water or distinct basins", i)
		}
		if _, duplicate := seen[key]; duplicate {
			return nil, fmt.Errorf("free surface: repeated wet face %d–%d", f.From, f.To)
		}
		seen[key] = struct{}{}
		depth := float64(EffectiveDepthM)
		if f.ChannelEvidenceID != "" {
			if topologyManifestSHA == "" || f.SillWetDepthM <= 0 || !finite(f.SillWetDepthM) {
				return nil, fmt.Errorf("free surface: extra channel %d has no identified graph or evidence-backed wet sill depth", i)
			}
			depth = min(depth, f.SillWetDepthM)
		} else if f.SillWetDepthM != 0 {
			return nil, fmt.Errorf("free surface: unidentified sill depth on face %d", i)
		}
		g := (gravity * depth * depth / ReferenceLinearDragMPS) * (f.WetLengthM / f.DistanceM)
		if !finite(g) || g <= 0 {
			return nil, fmt.Errorf("free surface: invalid conductance on face %d", i)
		}
		s.faces[i] = wetFace{Face: f, conductance: g}
		s.edges[f.From] = append(s.edges[f.From], i)
		s.edges[f.To] = append(s.edges[f.To], i)
	}
	s.graphSHA256 = graphIdentity(nodes, faces, topologyManifestSHA)
	return s, nil
}

// InitialState binds independently prepared opening stocks to this solver.
// It does not synthesize or recenter water, ice or heat.
func (s *Solver) InitialState(stocks []NodeState) (State, error) {
	if len(stocks) != len(s.nodes) {
		return State{}, fmt.Errorf("free surface: opening stocks do not match the graph")
	}
	return State{
		GraphSHA256:     s.graphSHA256,
		Nodes:           slices.Clone(stocks),
		FaceRemainderKg: make([]float64, len(s.faces)),
	}, nil
}

func graphIdentity(nodes []Node, faces []Face, source string) string {
	h := sha256.New()
	h.Write([]byte(StateVersion))
	h.Write([]byte{0})
	h.Write([]byte(source))
	var b [8]byte
	write := func(value uint64) {
		binary.LittleEndian.PutUint64(b[:], value)
		h.Write(b[:])
	}
	write(uint64(len(nodes)))
	for _, n := range nodes {
		write(uint64(n.AreaM2))
		write(uint64(n.ReferenceLoadKg))
		write(uint64(n.Basin))
		if n.OpenOcean {
			write(1)
		} else {
			write(0)
		}
	}
	write(uint64(len(faces)))
	for _, f := range faces {
		write(uint64(f.From))
		write(uint64(f.To))
		write(math.Float64bits(f.WetLengthM))
		write(math.Float64bits(f.DistanceM))
		write(math.Float64bits(f.SillWetDepthM))
		write(uint64(len(f.ChannelEvidenceID)))
		h.Write([]byte(f.ChannelEvidenceID))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Step applies only pressure-driven liquid exchange. The opening snapshot
// already includes any separately booked rain, melt, evaporation or phase
// changes. There is no exchange with outside water, energy, or momentum.
func (s *Solver) Step(prior State, seconds int64) (Result, error) {
	if seconds < 0 || len(prior.Nodes) != len(s.nodes) || len(prior.FaceRemainderKg) != len(s.faces) {
		return Result{}, fmt.Errorf("free surface: state dimensions or time do not match the fixed graph")
	}
	if prior.GraphSHA256 != s.graphSHA256 {
		return Result{}, fmt.Errorf("free surface: state belongs to a different wet graph")
	}
	initial := make([]float64, len(s.nodes))
	for i, stock := range prior.Nodes {
		if stock.LiquidKg < 0 || stock.FloatingKg < 0 || (stock.LiquidKg == 0 && stock.LiquidSensibleJ != (model.WideJ{})) {
			return Result{}, fmt.Errorf("free surface: invalid opening stock %d", i)
		}
		initial[i] = pressureHead(s.nodes[i], stock)
	}
	for i, frac := range prior.FaceRemainderKg {
		if !finite(frac) || math.Abs(frac) >= 1 {
			return Result{}, fmt.Errorf("free surface: invalid face remainder %d", i)
		}
	}
	out := Result{
		State: State{GraphSHA256: prior.GraphSHA256, Nodes: slices.Clone(prior.Nodes), FaceRemainderKg: slices.Clone(prior.FaceRemainderKg)},
		Faces: make([]Transfer, len(s.faces)),
		HeadM: slices.Clone(initial),
	}
	for i, f := range s.faces {
		out.Faces[i].From, out.Faces[i].To = f.From, f.To
	}
	if seconds == 0 || len(s.faces) == 0 {
		return out, nil
	}
	head, iterations, residual, err := s.solveHead(initial, float64(seconds))
	if err != nil {
		return Result{}, err
	}
	out.PressureIterations = iterations
	out.PressureResidualM = residual
	if err := s.settle(prior, head, float64(seconds), &out); err != nil {
		return Result{}, err
	}
	for i, stock := range out.State.Nodes {
		out.HeadM[i] = pressureHead(s.nodes[i], stock)
		out.MaxSettlementHeadGapM = max(out.MaxSettlementHeadGapM, math.Abs(out.HeadM[i]-head[i]))
	}
	return out, nil
}

func pressureHead(n Node, s NodeState) float64 {
	// Subtract the near-equal extensive loads before converting to float.
	total := uint64(s.LiquidKg) + uint64(s.FloatingKg)
	ref := uint64(n.ReferenceLoadKg)
	delta := float64(max(total, ref) - min(total, ref))
	if total < ref {
		delta = -delta
	}
	return delta / (FreshwaterDensityKgM3 * float64(n.AreaM2))
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
