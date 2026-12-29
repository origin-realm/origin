package wetstep

import (
	"fmt"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
	"github.com/origin-realm/origin/world/earth/ocean/wetheat"
	"github.com/origin-realm/origin/world/earth/water"
)

const pressureStepsPerDay = 8

// PhaseWindow limits the local stock allowed to equilibrate. It is not
// a precipitation request or an extra thermal forcing. Unidentified lakes
// and fixed-shelf liquid do not acquire an implicit saline phase law.
type PhaseWindow struct {
	Node   int
	Limits dynamicsea.PhaseLimits
}

type PhaseReceipt struct {
	Node int
	dynamicsea.PhaseDay
}

type PressureFace struct {
	From, To        int
	NetLiquidKg     int64
	GrossLiquidKg   int64
	DonorLimitedKg  int64
	LiquidSensibleJ model.WideJ
}

type Result struct {
	State                                    State
	Postings                                 []PostingReceipt
	Phases                                   []PhaseReceipt
	PressureFaces                            []PressureFace
	HeatFaces                                []wetheat.FaceData
	HeadM                                    []float64
	PressureSubsteps, HeatIterations         int
	PressureIterations                       int // Sum over the completed pressure substeps.
	PressureResidualM, MaxSettlementHeadGapM float64
	Basins                                   []BasinBudget
	SimpleFlotation                          []SimpleFlotationReceipt   `json:",omitempty"`
	SimplePhases                             []SimplePhaseReceipt       `json:",omitempty"`
	DeferredSimpleContacts                   []DeferredSimpleContact    `json:",omitempty"`
	IcebergFaces                             []water.IcebergFaceReceipt `json:",omitempty"`
	IcebergNoWetExitKg                       int64                      `json:",omitempty"`
}

// SourceQuote is an uncommittable material preview for downstream budgets.
// Step must still consume the original prior and complete independent receipts.
type SourceQuote struct {
	Nodes           []NodeStock
	Postings        []PostingReceipt
	SimpleFlotation []SimpleFlotationReceipt `json:",omitempty"`
}

func (s *Solver) QuoteSources(prior State, posts []Posting) (SourceQuote, error) {
	if err := s.verifyCut(prior); err != nil {
		return SourceQuote{}, err
	}
	nodes := slices.Clone(prior.Nodes)
	var flotation []SimpleFlotationReceipt
	receipts, err := s.applyPostings(nodes, posts, &flotation)
	if err != nil {
		return SourceQuote{}, err
	}
	return SourceQuote{Nodes: nodes, Postings: receipts, SimpleFlotation: flotation}, nil
}

// Step consumes paired, externally authorised physical receipts, optionally
// equilibrates covered marine phase stores, moves liquid+enthalpy by the
// reference pressure closure at daily eighths, then diffuses sensible
// heat only on the same faces. The caller decides the atmospheric
// counterpart of every paid event. Rejection is pure: no stock is mutated.
func (s *Solver) Step(prior State, posts []Posting, phase []PhaseWindow, seconds int64) (Result, error) {
	return s.StepWithSimpleContacts(prior, posts, phase, seconds, nil)
}

// StepWithSimpleContacts is the shallow new physics lane; grants come
// from true local surface windows already funded upstream. Nil grants
// preserve detached snow and do not melt an unsupported residual or berg.
func (s *Solver) StepWithSimpleContacts(prior State, posts []Posting, phase []PhaseWindow, seconds int64, grants []SimpleContactGrant) (Result, error) {
	if seconds <= 0 || seconds > model.SecondsPerDay {
		return Result{}, fmt.Errorf("wet step: an interval must belong to one physical day")
	}
	if s.icebergDrift != nil && seconds != model.SecondsPerDay {
		return Result{}, fmt.Errorf("wet step: simple flotation and iceberg movement consume one native day")
	}
	if s.icebergDrift == nil && len(grants) != 0 {
		return Result{}, fmt.Errorf("wet step: a new heat contact cannot enter /1")
	}
	quote, err := s.QuoteSources(prior, posts)
	if err != nil {
		return Result{}, err
	}
	next := State{Scheme: prior.Scheme, GraphSHA256: prior.GraphSHA256, RouteSHA256: prior.RouteSHA256, Nodes: quote.Nodes}
	o := Result{Postings: quote.Postings, Phases: make([]PhaseReceipt, 0, len(phase)), SimpleFlotation: quote.SimpleFlotation,
		PressureFaces: make([]PressureFace, len(s.graph.faces))}
	usedPhase := make(map[int]bool, len(phase))
	for _, p := range quote.Postings {
		if p.Accepted && p.Kind == PaidPhase {
			usedPhase[p.Node] = true
		}
	}
	for _, p := range phase {
		if p.Node < 0 || p.Node >= len(next.Nodes) || s.graph.support[p.Node].Class != CertifiedOpen || usedPhase[p.Node] {
			return Result{}, fmt.Errorf("wet step: invalid or repeated local phase window")
		}
		usedPhase[p.Node] = true
		event, err := dynamicsea.Equilibrate(next.Nodes[p.Node].Column, SalineFreezingMK, p.Limits)
		if err != nil {
			return Result{}, err
		}
		before := next.Nodes[p.Node]
		next.Nodes[p.Node].Column = event.State
		if s.icebergDrift != nil {
			if err := simpleRebalance(s.graph.support[p.Node], p.Node, "phase-window", before, &next.Nodes[p.Node], &o.SimpleFlotation); err != nil {
				return Result{}, err
			}
		}
		if err := validateStock(s.graph.support[p.Node], next.Nodes[p.Node]); err != nil {
			return Result{}, fmt.Errorf("wet step: phase window has unsupported remaining material at node %d: %w", p.Node, err)
		}
		o.Phases = append(o.Phases, PhaseReceipt{Node: p.Node, PhaseDay: event})
	}
	if s.icebergDrift != nil {
		if err := s.settleSimplePhases(next.Nodes, &o, grants); err != nil {
			return Result{}, err
		}
		o.IcebergFaces, o.IcebergNoWetExitKg, err = s.driftIcebergs(next.Nodes, o.Postings, seconds)
		if err != nil {
			return Result{}, err
		}
	}
	nodes, err := s.pressureStocks(next.Nodes)
	if err != nil {
		return Result{}, err
	}
	cut := freesurface.State{GraphSHA256: prior.GraphSHA256, Nodes: nodes, FaceRemainderKg: prior.PressureRemainderKg}
	for i, f := range s.graph.faces {
		o.PressureFaces[i].From, o.PressureFaces[i].To = f.From, f.To
	}
	// A full source day at the predeclared spacing, with the same
	// maximum interval for shorter source receipts inside a day.
	const maxSeconds = model.SecondsPerDay / pressureStepsPerDay
	remain := seconds
	for remain > 0 {
		part := min(remain, maxSeconds)
		pressure, err := s.pressure.Step(cut, part)
		if err != nil {
			return Result{}, err
		}
		cut = pressure.State
		o.HeadM = pressure.HeadM
		o.PressureSubsteps++
		o.PressureIterations += pressure.PressureIterations
		o.PressureResidualM = max(o.PressureResidualM, pressure.PressureResidualM)
		o.MaxSettlementHeadGapM = max(o.MaxSettlementHeadGapM, pressure.MaxSettlementHeadGapM)
		for i, f := range pressure.Faces {
			a := &o.PressureFaces[i]
			if a.From != f.From || a.To != f.To {
				return Result{}, fmt.Errorf("wet step: pressure edge identity changed")
			}
			gross := max(f.LiquidKg, -f.LiquidKg)
			if gross > math.MaxInt64-a.GrossLiquidKg || f.DonorLimitedKg > math.MaxInt64-a.DonorLimitedKg {
				return Result{}, fmt.Errorf("wet step: pressure face total exceeds range")
			}
			a.GrossLiquidKg += gross
			a.NetLiquidKg += f.LiquidKg // bounded by the checked cumulative gross amount.
			a.DonorLimitedKg += f.DonorLimitedKg
			a.LiquidSensibleJ, err = model.AddWideJ(a.LiquidSensibleJ, f.LiquidSensibleJ)
			if err != nil {
				return Result{}, err
			}
		}
		remain -= part
	}
	heat, heatFaces, iterations, err := s.mixing.StepImplicit(cut.Nodes, seconds)
	if err != nil {
		return Result{}, err
	}
	if len(heat) != len(next.Nodes) || len(heatFaces) != len(s.graph.faces) {
		return Result{}, fmt.Errorf("wet step: incompatible heat and pressure state")
	}
	for i, f := range heatFaces {
		if f.From != s.graph.faces[i].From || f.To != s.graph.faces[i].To {
			return Result{}, fmt.Errorf("wet step: heat edge identity changed")
		}
	}
	for i, n := range cut.Nodes {
		if n.FloatingKg != nodes[i].FloatingKg {
			return Result{}, fmt.Errorf("wet step: horizontal liquid motion changed floating load")
		}
		next.Nodes[i].Column.LiquidKg = n.LiquidKg
		next.Nodes[i].Column.LiquidSensibleJ = heat[i]
		if err := validateStock(s.graph.support[i], next.Nodes[i]); err != nil {
			return Result{}, err
		}
	}
	next.PressureRemainderKg = cut.FaceRemainderKg
	o.State, o.HeatFaces, o.HeatIterations = next, heatFaces, iterations
	o.Basins, err = s.audit(prior, o)
	if err != nil {
		return Result{}, err
	}
	return o, nil
}
