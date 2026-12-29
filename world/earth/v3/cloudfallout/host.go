package cloudfallout

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
)

// ComputeFull decorates the actual original B operators, not a completed B
// result. E/radiation/transport run once unchanged; old cloud landing occurs
// before the one ordinary residual-P plan. One final Wet.Step and a required
// independent full-source audit are the only path to a returned candidate.
// This function never issues native/file ACKs or starts a world itself.
func ComputeFull(layout model.Grid, before State, forcing []model.Forcing, drivers []model.V2Drivers, cut string, physical *v3.Physical, b FullBinding, stateSHA func(v3.State) string, audit AuditFull) (DayResult, error) {
	if physical == nil || audit == nil || stateSHA == nil || cut == "" || !isFullLandingPolicy(before.Identity.LandingPolicyID) {
		return DayResult{}, fmt.Errorf("C full fallout: missing real physical/source-hash/full-audit binding")
	}
	if err := validateIdentity(before.Identity, b.Base); err != nil {
		return DayResult{}, err
	}
	if !reflect.DeepEqual(layout, b.Base.Layout) || SitesSHA256(physical.Sites()) != SitesSHA256(b.Base.Sites) {
		return DayResult{}, fmt.Errorf("C full fallout: planner sites/geometry are not the actual same B material")
	}
	mesh, err := physical.CloudFalloutAirMesh()
	if err != nil {
		return DayResult{}, err
	}
	pressure := make([]float64, len(b.Base.Columns))
	for i, c := range b.Base.Columns {
		pressure[i] = c.FixedPressurePa
	}
	actualColumns, err := cloudc.BindColumns(layout, mesh, pressure)
	if err != nil || !slices.Equal(actualColumns, b.Base.Columns) {
		return DayResult{}, fmt.Errorf("C full fallout: cloud and original B thermal/transport dry columns differ")
	}
	opening, err := physical.BindOpening(cut, cloneCore(before.Core), nil)
	if err != nil {
		return DayResult{}, err
	}
	ops := opening.CloudSources()
	if b.Wet == nil || !hasBoundWetVerifier(b, before.Core.Wet.Scheme) || !reflect.DeepEqual(b.WetSupports, ops.WetSupports) || !reflect.DeepEqual(b.IceSupports, ops.IceSupports) {
		return DayResult{}, fmt.Errorf("C full fallout: actual wet/fixed materials or independent state verification missing")
	}
	if reflect.TypeOf(b.Wet) != reflect.TypeOf(ops.Wet) || !reflect.TypeOf(b.Wet).Comparable() || b.Wet != ops.Wet {
		return DayResult{}, fmt.Errorf("C full fallout: preview/final wet solver is not the original B instance")
	}
	var pre *FullPreflight
	var planned v3.CloudFalloutPlanResult
	var captured DayResult
	auditCalls := 0
	planCalls := 0
	gate := &fullWetGate{engine: ops.Wet, receiver: &pre}
	ops.Wet = gate
	ops.PlanAfterAir = func(g model.Grid, old v3.State, e v3.Prepared, a model.AirTransfer, f []model.Forcing, d []model.V2Drivers) (v3.Planned, error) {
		planCalls++
		if planCalls != 1 {
			return v3.Planned{}, fmt.Errorf("C full fallout: attempted second ordinary-P plan")
		}
		// old is the private plan input, not the host opening. Forecast
		// still seals its own copy before the physical planner can run.
		seamCore := old
		seamCore.Dry = slices.Clone(e.Dry)
		for i := range seamCore.Dry {
			seamCore.Dry[i].Heat.Air = a.Air[i]
			seamCore.Dry[i].VaporKg = a.VaporKg[i]
		}
		seam := Seam{OpeningCut: cut, BeforePSHA256: stateSHA(cloneCore(seamCore)), Core: seamCore, Requests: slices.Clone(e.Requests), Prepared: e, Air: a}
		p, err := Forecast(b.Base, before, seam)
		if err != nil {
			return v3.Planned{}, err
		}
		pre, err = PrepareFull(p, b)
		if err != nil {
			return v3.Planned{}, err
		}
		planned, err = physical.PlanCloudFallout(cut, g, old, e, a, f, d, pre.PlannerInput())
		if err != nil {
			return v3.Planned{}, err
		}
		if err := pre.checkOrdinary(planned.Plan.WetPosts); err != nil {
			return v3.Planned{}, err
		}
		planned.Plan.WetPosts, err = uniquePosts(pre.CloudPosts(), planned.Plan.WetPosts)
		if err != nil {
			return v3.Planned{}, err
		}
		return planned.Plan, nil
	}
	ops.Audit = func(g model.Grid, _ v3.State, next v3.State, f []model.Forcing, d []model.V2Drivers, t v3.Trace) (model.Budget, error) {
		auditCalls++
		if auditCalls != 1 || pre == nil || gate.calls != 1 || gate.final == nil {
			return model.Budget{}, fmt.Errorf("C full fallout: incomplete one-day source/final-state transaction")
		}
		ordinary := OrdinaryResult{Core: next, Trace: t, AppliedRequests: slices.Clone(pre.applied.residual), OrdinaryRunoff: slices.Clone(planned.OrdinaryRunoff), CoreStateSHA256: stateSHA(cloneCore(next))}
		applied, receivers, err := pre.confirm(ordinary, planned, *gate.final)
		if err != nil {
			return model.Budget{}, err
		}
		post, err := FinalizeAfterOrdinary(applied, ordinary)
		if err != nil {
			return model.Budget{}, err
		}
		if len(t.FinalTemperature) != len(g.Cells) {
			return model.Budget{}, fmt.Errorf("C full fallout: actual ordinary surface temperatures missing")
		}
		temperatures, err := physical.CloudFalloutTemperatures(g, post.State.Core)
		if err != nil {
			return model.Budget{}, err
		}
		trace := FullTrace{OpeningCut: cut, BeforePSHA256: pre.applied.plan.seam.BeforePSHA256, Forcing: slices.Clone(f), Drivers: slices.Clone(d), OriginalSeam: pre.applied.plan.seam,
			Core: t, CoreState: next, CoreStateSHA256: ordinary.CoreStateSHA256, Cells: post.Cells, FinalTemperature: temperatures, Receivers: receivers}
		payments, err := sitePayments(applied, t)
		if err != nil {
			return model.Budget{}, err
		}
		trace.SitePayments = payments
		captured = DayResult{State: post.State, Trace: trace}
		// The independent reader sees private copies. It cannot mutate either
		// caller-owned opening state or the physical candidate it is checking.
		auditGrid := g
		auditGrid.Cells = slices.Clone(g.Cells)
		budget, err := audit(auditGrid, cloneFalloutState(before), cloneFullResult(captured))
		if err != nil {
			return model.Budget{}, err
		}
		if budget.Water.Residual != "0" || budget.Heat.Residual != "0" || budget.Flora.Residual != "0" {
			return model.Budget{}, fmt.Errorf("C full fallout: independent new-world water/heat/carbon audit did not close")
		}
		captured.Budget = budget
		return budget, nil
	}
	core, err := opening.ComputeCloud(slices.Clone(forcing), slices.Clone(drivers), ops)
	if err != nil {
		return DayResult{}, err
	}
	if auditCalls != 1 || gate.calls != 1 || !reflect.DeepEqual(core.State, captured.Trace.CoreState) {
		return DayResult{}, fmt.Errorf("C full fallout: final core was changed after independent source/state audit")
	}
	captured.Budget = core.Budget
	return captured, nil
}

type fullWetGate struct {
	engine   v3.WetEngine
	receiver **FullPreflight
	calls    int
	final    *wetstep.Result
}

func (g *fullWetGate) QuoteSources(prior wetstep.State, posts []wetstep.Posting) (wetstep.SourceQuote, error) {
	return g.engine.QuoteSources(prior, posts)
}
func (g *fullWetGate) Step(prior wetstep.State, posts []wetstep.Posting, phases []wetstep.PhaseWindow, seconds int64) (wetstep.Result, error) {
	return g.stepFinal(prior, posts, phases, seconds, false, nil)
}

func sitePayments(a Applied, t v3.Trace) ([]SitePaymentTrace, error) {
	if len(t.FinalDry.Condensation) != len(a.cells) {
		return nil, fmt.Errorf("C full fallout: actual remaining-vapor source confirmations missing")
	}
	out := make([]SitePaymentTrace, 0, len(a.residual))
	for _, r := range a.residual {
		var paid model.WaterV2Demand
		found := false
		for _, p := range t.FinalDry.Condensation[r.Site.Cell].Confirmed {
			if p.SiteID == r.Site.ID {
				if found {
					return nil, fmt.Errorf("C full fallout: duplicate actual vapor receiver")
				}
				paid = p.Requested
				found = true
			}
		}
		if !found || paid.RainKg > r.Vapor.RainKg || paid.SnowKg > r.Vapor.SnowKg || paid.DewKg > r.Vapor.DewKg || paid.EvapKg != 0 {
			return nil, fmt.Errorf("C full fallout: ordinary source payment exceeded real residual request")
		}
		var extraL, extraI int64
		for _, p := range a.cells[r.Site.Cell].Settled.Sites {
			if p.SiteID == r.SiteID {
				extraL, extraI = p.ExtraLiquidKg, p.ExtraIceKg
			}
		}
		out = append(out, SitePaymentTrace{SiteID: r.SiteID, Cell: r.Site.Cell, Original: r.Original, VaporResidual: r.Vapor, VaporPaid: paid,
			VaporUnmet: model.WaterV2Demand{RainKg: r.Vapor.RainKg - paid.RainKg, SnowKg: r.Vapor.SnowKg - paid.SnowKg, DewKg: r.Vapor.DewKg - paid.DewKg}, CloudRainCreditKg: r.RainCreditKg, CloudSnowCreditKg: r.SnowCreditKg, ExtraLiquidKg: extraL, ExtraIceKg: extraI})
	}
	return out, nil
}
