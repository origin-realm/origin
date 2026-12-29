package v3

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type CloudFalloutPlanInput struct {
	Requests    map[int]model.WaterV2Demand
	BarePrior   map[int]water.DryStateV3
	FixedPrior  map[int]water.IceSupportStockV3
	WetPrior    map[int]wetstep.NodeStock
	WetWarmCap  map[int]model.WideJ
	ExtraRunoff []runoff.RunoffInput
}
type CloudFalloutPlanResult struct {
	Plan           Planned
	BareConsumed   map[int]water.DryStateV3
	FixedConsumed  map[int]water.IceSupportStockV3
	OrdinaryRunoff []runoff.RunoffInput
}

func (p *Physical) PlanCloudFallout(cut string, g model.Grid, old State, e Prepared, a model.AirTransfer, f []model.Forcing, d []model.V2Drivers, changes CloudFalloutPlanInput) (CloudFalloutPlanResult, error) {
	if p == nil || cut == "" || len(g.Cells) == 0 || len(g.Cells) != len(old.Dry) || len(e.Dry) != len(old.Dry) || len(e.Requests) != len(old.Dry) || len(e.DryEvap) != len(old.Dry) || len(e.Surface) != len(old.Dry) || len(a.Air) != len(old.Dry) || len(a.VaporKg) != len(old.Dry) || len(e.IceEvap) != len(old.Ice) || len(e.FixedHeat) != len(old.Ice) {
		return CloudFalloutPlanResult{}, fmt.Errorf("v3 cloud fallout: incomplete original one-day source frame")
	}
	count := 0
	for _, sites := range p.sites {
		count += len(sites)
	}
	if len(changes.Requests) != count {
		return CloudFalloutPlanResult{}, fmt.Errorf("v3 cloud fallout: incomplete/foreign same-site residual requests")
	}
	out := CloudFalloutPlanResult{BareConsumed: make(map[int]water.DryStateV3), FixedConsumed: make(map[int]water.IceSupportStockV3)}
	cloud := cloudFalloutPlanning{changes: changes, capture: &out}
	plan, err := p.planLocal(cut, g, old, e, a, &cloud)
	if err != nil {
		return CloudFalloutPlanResult{}, err
	}
	out.Plan = plan
	return out, nil
}
func validateCloudFalloutIcePrior(original, actual water.IceSupportStockV3) error {
	preserved := actual
	preserved.Snow = original.Snow
	if preserved != original || actual.Snow.Kg < original.Snow.Kg || actual.Snow.ColdJ != original.Snow.ColdJ {
		return fmt.Errorf("v3 cloud fallout: staged fixed receiver changed old day/SMB/cold or lost snow")
	}
	return nil
}

// CloudFalloutAirMesh exposes the already-bound B dry-column frame only.
// The legacy A adapter has no such mesh and cannot be silently mixed in.
func (p *Physical) CloudFalloutAirMesh() (model.AirMesh, error) {
	bound, ok := p.thermal.(interface{ AirMesh() model.AirMesh })
	if !ok {
		return model.AirMesh{}, fmt.Errorf("v3 cloud fallout: explicit same-B thermal/transport column is required")
	}
	return bound.AirMesh(), nil
}

// CloudFalloutTemperatures reports the actual already-selected B thermal
// implementation after the local cloud Air update. It changes no stock and
// introduces neither a second H(T) formula nor another surface transaction.
func (p *Physical) CloudFalloutTemperatures(g model.Grid, state State) ([]model.Temperatures, error) {
	if len(g.Cells) != len(state.Dry) {
		return nil, fmt.Errorf("v3 cloud fallout: incomplete final diagnostic state")
	}
	out := make([]model.Temperatures, len(g.Cells))
	for i, c := range g.Cells {
		temp, _, err := p.thermal.DiagnoseDryV3(c, state.Dry[i].Heat.Model())
		if err != nil {
			return nil, err
		}
		out[i] = temp
	}
	return out, nil
}
