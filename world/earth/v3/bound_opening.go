package v3

import (
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
)

// BoundOpening is an opaque capability for an actual concrete physical day.
// General Operators callers cannot replace the physical quote used by it.
type BoundOpening struct {
	layout    model.Grid
	opening   State
	operators Operators
}

func (p *Physical) BindOpening(cut string, opening State, audit func(model.Grid, State, State, []model.Forcing, []model.V2Drivers, Trace) (model.Budget, error)) (BoundOpening, error) {
	ops, err := p.Operators(cut, opening, audit)
	if err != nil {
		return BoundOpening{}, err
	}
	return BoundOpening{layout: p.config.Layout, opening: opening, operators: ops}, nil
}

func (b BoundOpening) Compute(forcing []model.Forcing, drivers []model.V2Drivers) (DayResult, error) {
	if b.operators.openingPrepare == nil {
		return DayResult{}, fmt.Errorf("v3: no bound opening quotation")
	}
	return computeDetailed(b.layout, b.opening, forcing, drivers, b.operators, true)
}

func (b BoundOpening) WetAreaM2(node int) int64 { return b.operators.WetSupports[node].AreaM2 }

// CloudSources supplies an isolated view of the three materials checked by
// the coupled host. No opening, terrain, preparation or finalizer escapes.
func (b BoundOpening) CloudSources() Operators {
	return Operators{Wet: b.operators.Wet, WetSupports: slices.Clone(b.operators.WetSupports), IceSupports: slices.Clone(b.operators.IceSupports)}
}

// ComputeCloud lets the cloud host insert its one ordinary-rain plan, gated
// wet transaction and complete audit. It cannot replace the physical quote
// or the final runoff solver, even if the supplied Operators has other fields.
func (b BoundOpening) ComputeCloud(forcing []model.Forcing, drivers []model.V2Drivers, cloud Operators) (DayResult, error) {
	b.operators.Wet, b.operators.PlanAfterAir, b.operators.Audit = cloud.Wet, cloud.PlanAfterAir, cloud.Audit
	return b.Compute(forcing, drivers)
}
