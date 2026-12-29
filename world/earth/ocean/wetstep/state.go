package wetstep

import (
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
	"github.com/origin-realm/origin/world/earth/ocean/wetheat"
	"github.com/origin-realm/origin/world/earth/water"
)

const (
	StateScheme       = "origin.earth.wetstep/1"
	SimpleStateScheme = "origin.earth.wetstep/simple-float-1"
	OpeningKgM2       = 50_000

	// SalineFreezingMK is the fixed wet-step threshold in mK, not a local seawater value.
	// It was 119 mK warmer than the 271,231 mK surface reference (2 mK tolerance).
	// Call [dynamicsea.Equilibrate] twice on the same opening column and limits,
	// once with this threshold and once with your in-situ threshold in mK.
	// Check both errors before comparing FrozenKg. With 50,000 kg of liquid
	// at 271,300 mK, no ice, and limits of 50,000 kg freeze and 0 kg melt,
	// the model froze 30 kg at SalineFreezingMK and 0 kg at 271,231 mK.
	SalineFreezingMK = 271_350
)

// NodeStock keeps floating icebergs separate from the sea ice that can
// exchange phase with the active liquid layer. Both load the free surface.
type NodeStock struct {
	Column                dynamicsea.Column
	FloatingSnowKg        int64
	FloatingSnowSensibleJ model.WideJ
	IcebergKg             int64
	IcebergSensibleJ      model.WideJ
	DetachedSnowKg        int64       `json:",omitempty"`
	DetachedSnowSensibleJ model.WideJ `json:",omitzero"`
	DetachedProvedKg      int64       `json:",omitempty"`
	DetachedPatchLo       int64       `json:",omitempty"` // Area-strip endpoints in 1/900 m².
	DetachedPatchHi       int64       `json:",omitempty"`
}

type State struct {
	Scheme              string
	GraphSHA256         string
	RouteSHA256         string
	Nodes               []NodeStock
	PressureRemainderKg []float64
}

// ParentOpening is a freshly prepared initial-condition receipt, not a
// later whole cell. The former uniform parent temperature is an explicit
// authored opening assumption, not a recovered subgrid observation.
type ParentOpening struct {
	LiquidKg, SeaIceKg, IcebergKg int64
	AbsoluteLiquidJ               model.WideJ
}

type ParentStock struct {
	AreaM2                                                                 int64
	CertifiedOpenAreaM2, UnknownClosedAreaM2, ShelfUnderlayAreaM2          int64
	LiquidKg, SeaIceKg, IcebergKg, FloatingSnowKg                          int64
	LiquidSensibleJ, IceSensibleJ, IcebergSensibleJ, FloatingSnowSensibleJ model.WideJ
	DetachedSnowKg                                                         int64       `json:",omitempty"`
	DetachedSnowSensibleJ                                                  model.WideJ `json:",omitzero"`
	DetachedProvedKg                                                       int64       `json:",omitempty"`
}

type Solver struct {
	graph        *Topology
	pressure     *freesurface.Solver
	mixing       *wetheat.Solver
	routes       map[string]RouteBinding
	routeSHA     string
	icebergDrift *water.IcebergDrift // Present only for SimpleStateScheme.
}

func New(graph *Topology) (*Solver, error) {
	return NewWithRouteEvidence(graph, "", nil)
}

func NewWithRouteEvidence(graph *Topology, sourceSHA256 string, routes []RouteBinding) (*Solver, error) {
	return newWithRouteEvidence(graph, sourceSHA256, routes, freesurface.NewBound)
}

type pressureBuilder func([]freesurface.Node, []freesurface.Face, string) (*freesurface.Solver, error)

func newWithRouteEvidence(graph *Topology, sourceSHA256 string, routes []RouteBinding, buildPressure pressureBuilder) (*Solver, error) {
	if graph == nil || len(graph.support) == 0 {
		return nil, fmt.Errorf("wet step: missing verified graph")
	}
	physics := make([]freesurface.Node, len(graph.support))
	for i, n := range graph.support {
		if n.AreaM2 <= 0 || n.AreaM2 > math.MaxInt64/OpeningKgM2 {
			return nil, fmt.Errorf("wet step: opening mass cannot be represented at node %d", i)
		}
		physics[i] = freesurface.Node{AreaM2: n.AreaM2, ReferenceLoadKg: n.AreaM2 * OpeningKgM2, Basin: n.SourceBasin, OpenOcean: n.Class == CertifiedOpen}
	}
	pressure, err := buildPressure(physics, graph.faces, graph.sha)
	if err != nil {
		return nil, err
	}
	mixing, err := wetheat.NewBound(physics, graph.faces, graph.sha)
	if err != nil {
		return nil, err
	}
	routeIndex, routeSHA, err := validateRoutes(graph, sourceSHA256, routes)
	if err != nil {
		return nil, err
	}
	return &Solver{graph: graph, pressure: pressure, mixing: mixing, routes: routeIndex, routeSHA: routeSHA}, nil
}

// NewSimpleWithRouteEvidence opts in on a fresh world only. The /1 engine
// with its prior source and phase rules remains the default and is unchanged.
func NewSimpleWithRouteEvidence(graph *Topology, sourceSHA256 string, routes []RouteBinding) (*Solver, error) {
	return newSimpleWithRouteEvidence(graph, sourceSHA256, routes, freesurface.NewBound)
}

// NewSimpleWithTightPressure changes only the pressure stopping rule. Use it
// only in a world whose pinned recipe explicitly selects the tighter solver.
func NewSimpleWithTightPressure(graph *Topology, sourceSHA256 string, routes []RouteBinding) (*Solver, error) {
	return newSimpleWithRouteEvidence(graph, sourceSHA256, routes, freesurface.NewBoundWithTightPressure)
}

func newSimpleWithRouteEvidence(graph *Topology, sourceSHA256 string, routes []RouteBinding, buildPressure pressureBuilder) (*Solver, error) {
	s, err := newWithRouteEvidence(graph, sourceSHA256, routes, buildPressure)
	if err != nil {
		return nil, err
	}
	s.icebergDrift, err = bindIcebergDrift(graph, nil)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Solver) stateScheme() string {
	if s.icebergDrift != nil {
		return SimpleStateScheme
	}
	return StateScheme
}

// InitialState accepts independently prepared subgrid stocks; nothing is
// presumed about connections outside the graph. The origin capsule must
// distinguish this wet graph and these stocks from the legacy cut.
func (s *Solver) InitialState(stocks []NodeStock) (State, error) {
	cells, err := s.pressureStocks(stocks)
	if err != nil {
		return State{}, err
	}
	bound, err := s.pressure.InitialState(cells)
	if err != nil {
		return State{}, err
	}
	return State{Scheme: s.stateScheme(), GraphSHA256: bound.GraphSHA256, RouteSHA256: s.routeSHA, Nodes: slices.Clone(stocks), PressureRemainderKg: bound.FaceRemainderKg}, nil
}

// InitialFromParent50M distributes a fresh, exactly 50 m liquid opening
// state to every supported wet part, including unknown/closed and under
// fixed shelves. The old absolute thermal reference is shifted once by
// an exact offset. Prefix rounding preserves every input sensible joule.
func (s *Solver) InitialFromParent50M(parent []ParentOpening) (State, error) {
	if len(parent) != s.graph.gridCount {
		return State{}, fmt.Errorf("wet step: parent opening does not cover the geographic grid")
	}
	stocks := make([]NodeStock, len(s.graph.support))
	for cell, p := range parent {
		nodes := s.graph.byCell[cell]
		var totalArea int64
		for _, node := range nodes {
			totalArea += s.graph.support[node].AreaM2
		}
		if p.SeaIceKg != 0 || p.IcebergKg != 0 || totalArea > math.MaxInt64/OpeningKgM2 || p.LiquidKg != OpeningKgM2*totalArea ||
			(totalArea == 0 && p.AbsoluteLiquidJ != (model.WideJ{})) {
			return State{}, fmt.Errorf("wet step: parent %d is not a freshly prepared 50 m opening", cell)
		}
		if totalArea == 0 {
			continue
		}
		relative, err := freesurface.Initial50MIntoReference(p.AbsoluteLiquidJ, totalArea, p.LiquidKg)
		if err != nil {
			return State{}, fmt.Errorf("wet step: initial parent %d: %w", cell, err)
		}
		all := relative.BigInt()
		var numerator, prefixJ, previous, areaWord big.Int
		var cumulative int64
		for _, node := range nodes {
			area := s.graph.support[node].AreaM2
			cumulative += area
			prefixJ.Quo(numerator.Mul(all, areaWord.SetInt64(cumulative)), big.NewInt(totalArea))
			share, err := model.WideJFromBig(numerator.Sub(&prefixJ, &previous))
			if err != nil {
				return State{}, err
			}
			previous.Set(&prefixJ)
			stocks[node].Column.LiquidKg = OpeningKgM2 * area
			stocks[node].Column.LiquidSensibleJ = share
		}
	}
	return s.InitialState(stocks)
}

// GatherParents is an exact spatial read projection. The aggregated
// stocks cannot be used as a substitute for the subgrid state on restart.
func (s *Solver) GatherParents(state State) ([]ParentStock, error) {
	if err := s.verifyCut(state); err != nil {
		return nil, err
	}
	parents := make([]ParentStock, s.graph.gridCount)
	for i, stock := range state.Nodes {
		support := s.graph.support[i]
		p := &parents[support.Cell]
		p.AreaM2 += support.AreaM2
		switch support.Class {
		case CertifiedOpen:
			p.CertifiedOpenAreaM2 += support.AreaM2
		case UnknownClosed:
			p.UnknownClosedAreaM2 += support.AreaM2
		case UnderFixedShelf:
			p.ShelfUnderlayAreaM2 += support.AreaM2
		}
		if stock.Column.LiquidKg > math.MaxInt64-p.LiquidKg || stock.Column.IceKg > math.MaxInt64-p.SeaIceKg || stock.IcebergKg > math.MaxInt64-p.IcebergKg || stock.FloatingSnowKg > math.MaxInt64-p.FloatingSnowKg || stock.DetachedSnowKg > math.MaxInt64-p.DetachedSnowKg {
			return nil, fmt.Errorf("wet step: parent %d mass is unrepresentable", support.Cell)
		}
		p.LiquidKg += stock.Column.LiquidKg
		p.SeaIceKg += stock.Column.IceKg
		p.IcebergKg += stock.IcebergKg
		p.FloatingSnowKg += stock.FloatingSnowKg
		p.DetachedSnowKg += stock.DetachedSnowKg
		p.DetachedProvedKg += stock.DetachedProvedKg
		var err error
		for _, pool := range []struct {
			out *model.WideJ
			in  model.WideJ
		}{
			{&p.LiquidSensibleJ, stock.Column.LiquidSensibleJ},
			{&p.IceSensibleJ, stock.Column.IceSensibleJ},
			{&p.IcebergSensibleJ, stock.IcebergSensibleJ},
			{&p.FloatingSnowSensibleJ, stock.FloatingSnowSensibleJ},
			{&p.DetachedSnowSensibleJ, stock.DetachedSnowSensibleJ},
		} {
			if *pool.out, err = model.AddWideJ(*pool.out, pool.in); err != nil {
				return nil, err
			}
		}
	}
	return parents, nil
}

func (s *Solver) pressureStocks(stocks []NodeStock) ([]freesurface.NodeState, error) {
	if len(stocks) != len(s.graph.support) {
		return nil, fmt.Errorf("wet step: stocks do not match the graph")
	}
	nodes := make([]freesurface.NodeState, len(stocks))
	for i, x := range stocks {
		if err := validateStock(s.graph.support[i], x); err != nil {
			return nil, fmt.Errorf("wet step: stock %d: %w", i, err)
		}
		if s.icebergDrift == nil && x.DetachedSnowKg != 0 || s.icebergDrift != nil && x.FloatingSnowKg > simpleDryLimit(s.graph.support[i], x) {
			return nil, fmt.Errorf("wet step: flotation stock at node %d does not belong to this scheme or exceeds dry support", i)
		}
		if x.IcebergKg > math.MaxInt64-x.Column.IceKg || x.FloatingSnowKg > math.MaxInt64-x.Column.IceKg-x.IcebergKg {
			return nil, fmt.Errorf("wet step: floating load overflows at %d", i)
		}
		floating := x.Column.IceKg + x.IcebergKg + x.FloatingSnowKg
		if x.DetachedSnowKg > math.MaxInt64-floating {
			return nil, fmt.Errorf("wet step: detached load overflows at %d", i)
		}
		nodes[i] = freesurface.NodeState{LiquidKg: x.Column.LiquidKg, FloatingKg: floating + x.DetachedSnowKg, LiquidSensibleJ: x.Column.LiquidSensibleJ}
	}
	return nodes, nil
}

func validateStock(support Support, n NodeStock) error {
	if !validColdStock(n.IcebergKg, n.IcebergSensibleJ) || !validColdStock(n.FloatingSnowKg, n.FloatingSnowSensibleJ) ||
		!validColdStock(n.DetachedSnowKg, n.DetachedSnowSensibleJ) ||
		!validDetachedProof(support, n) ||
		(n.FloatingSnowKg > 0 && n.Column.IceKg == 0) ||
		(support.Class == UnderFixedShelf && (n.Column.IceKg != 0 || n.IcebergKg != 0 || n.FloatingSnowKg != 0 || n.DetachedSnowKg != 0)) {
		return fmt.Errorf("invalid solid pool or unsupported floating load")
	}
	if _, err := dynamicsea.Diagnose(n.Column); err != nil {
		return err
	}
	return nil
}

func validColdStock(mass int64, sensible model.WideJ) bool {
	return (mass == 0 && sensible == (model.WideJ{})) || (mass > 0 && (sensible.High < 0 || sensible == (model.WideJ{})))
}

func (s *Solver) verifyCut(state State) error {
	cells, err := s.pressureStocks(state.Nodes)
	if err != nil {
		return err
	}
	pin, err := s.pressure.InitialState(cells)
	if err != nil {
		return err
	}
	if state.Scheme != s.stateScheme() || state.GraphSHA256 != pin.GraphSHA256 || state.RouteSHA256 != s.routeSHA || len(state.PressureRemainderKg) != len(s.graph.faces) {
		return fmt.Errorf("wet step: state belongs to a different wet graph or scheme")
	}
	for i, r := range state.PressureRemainderKg {
		if math.IsNaN(r) || math.IsInf(r, 0) || math.Abs(r) >= 1 {
			return fmt.Errorf("wet step: invalid pressure remainder at %d", i)
		}
	}
	return nil
}
