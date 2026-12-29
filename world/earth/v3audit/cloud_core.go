// New-context method only: the original Audit entry and all B laws remain unchanged.
package v3audit

import (
	"fmt"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"math/big"
	"slices"
)

func (a *Auditor) auditCloudCore(layout model.Grid, before, after v3.State, forcing []model.Forcing, drivers []model.V2Drivers, t v3.Trace, ctx CloudAuditContext) (model.Budget, error) {
	var budget model.Budget
	n := len(layout.Cells)
	if n == 0 || layout.Rows <= 0 || layout.Cols <= 0 || n != layout.Rows*layout.Cols || before.Day < 0 || after.Day != before.Day+1 || before.RunoffSHA256 != a.terrainSHA || after.RunoffSHA256 != a.terrainSHA || before.IceSupportsSHA256 != a.iceSHA || after.IceSupportsSHA256 != a.iceSHA || t.OpeningCut == "" {
		return budget, fmt.Errorf("V3 audit: candidate changed common day or immutable source identities")
	}
	if len(before.Dry) != n || len(after.Dry) != n || len(forcing) != n || len(drivers) != n || len(t.Prepared.Dry) != n || len(t.Prepared.Requests) != n || len(t.Prepared.Surface) != n || len(t.Prepared.DryEvap) != n || len(t.Air.Air) != n || len(t.Air.VaporKg) != n || len(t.Plan.Condensation) != n || len(t.Plan.BareDeposits) != n || len(t.Plan.DrySettled) != n || len(t.FinalDry.Cells) != n || len(t.FinalDry.Water) != n || len(t.FinalDry.BareDeposits) != n || len(t.FinalDry.Condensation) != n || len(t.FinalDry.Flora) != n || len(t.FinalDry.Temperature) != n || len(t.FinalTemperature) != n || len(before.Runoff) != len(a.terrain) || len(after.Runoff) != len(a.terrain) || len(t.Plan.RunoffIn) != len(a.terrain) || len(t.Prepared.RunoffDemand) != len(a.terrain) || len(before.Ice) != len(a.ice) || len(after.Ice) != len(a.ice) || len(t.Prepared.IceEvap) != len(a.ice) || len(t.Prepared.FixedHeat) != len(a.ice) || len(t.Plan.IceForcing) != len(a.ice) || len(t.Ice) != len(a.ice) {
		return budget, fmt.Errorf("V3 audit: incomplete actual day trace")
	}
	sites, err := a.sites(layout)
	if err != nil {
		return budget, err
	}
	if err := a.wet.CheckQuote(before.Wet, t.Prepared.LocalPosts, ctx.LocalOpeningQuote); err != nil {
		return budget, err
	}
	if len(t.SubmittedPosts) < len(t.Prepared.LocalPosts) || !slices.Equal(t.SubmittedPosts[:len(t.Prepared.LocalPosts)], t.Prepared.LocalPosts) {
		return budget, fmt.Errorf("V3 audit: paid opening quote is not final transaction prefix")
	}
	err = ctx.VerifyWet(before.Wet, t.SubmittedPosts, t.Plan.Phases, t.Wet)
	if err != nil {
		return budget, err
	}
	wet := struct {
		Components         [][]int
		Accepted, Rejected int
	}{Components: a.wet.components()}
	for _, p := range t.Wet.Postings {
		if p.Accepted {
			wet.Accepted++
		} else {
			wet.Rejected++
		}
	}
	if !sameWet(after.Wet, t.Wet.State) {
		return budget, fmt.Errorf("V3 audit: committed wet stocks differ from checked transaction")
	}
	var radiationIn, radiationOut big.Int
	var rawEvap, rawRain, rawSnow, rawDew, paidEvap, rain, snow, dew big.Int
	for cell, c := range layout.Cells {
		if drivers[cell].DayOfYear != int(before.Day%365)+1 || drivers[cell].CO2MilliPPM <= 0 {
			return budget, fmt.Errorf("V3 audit: divergent world calendar/gases")
		}
		req, err := requestFromRaw(c.AreaM2, forcing[cell], before.Dry[cell].Water.Carry)
		if err != nil {
			return budget, err
		}
		if req != t.Prepared.Requests[cell] || req.Carry != after.Dry[cell].Water.Carry {
			return budget, fmt.Errorf("V3 audit cell %d: raw rates or persisted fractions differ", cell)
		}
		rawEvap.Add(&rawEvap, number(req.Requested.EvapKg))
		rawRain.Add(&rawRain, number(req.Requested.RainKg))
		rawSnow.Add(&rawSnow, number(req.Requested.SnowKg))
		rawDew.Add(&rawDew, number(req.Requested.DewKg))
		for _, d := range []v3.DryCell{before.Dry[cell], after.Dry[cell], t.Prepared.Dry[cell]} {
			if d.VaporKg < 0 || d.Water.SoilLiquidKg < 0 || !validSolid(d.Water.Snow) || d.Flora.LiveKgC < 0 || d.Flora.DetritusKgC < 0 || !canonical(d.Heat.Air, c.AreaM2) || !canonical(d.Heat.Land, c.AreaM2) || !canonical(d.Heat.FixedIce, c.AreaM2) || energy(d.Heat.Air, c.AreaM2).Sign() < 0 || energy(d.Heat.Land, c.AreaM2).Sign() < 0 || energy(d.Heat.FixedIce, c.AreaM2).Sign() < 0 {
				return budget, fmt.Errorf("V3 audit cell %d: invalid dry owner/heat", cell)
			}
		}
		if after.Dry[cell].Water.SoilLiquidKg > c.LandNoIceM2*150 {
			return budget, fmt.Errorf("V3 audit: final soil exceeds actual bare capacity")
		}
		if err := a.checkSurface(cell, c, before, t, &radiationIn, &radiationOut); err != nil {
			return budget, err
		}
	}
	prepEvap, err := a.checkPreparation(layout, before, t, sites)
	if err != nil {
		return budget, err
	}
	paidEvap.Set(prepEvap)
	if err := checkAir(layout, t); err != nil {
		return budget, err
	}
	cond, err := a.checkCloudCondensation(layout, before, after, t, sites, ctx)
	if err != nil {
		return budget, err
	}
	for _, q := range cond {
		rain.Add(&rain, number(q.RainKg))
		snow.Add(&snow, number(q.SnowKg))
		dew.Add(&dew, number(q.DewKg))
	}
	if err := a.checkCloudIce(layout, before, after, t, sites, ctx); err != nil {
		return budget, err
	}
	if err := a.checkCloudTerrain(layout, before, after, t, sites, ctx); err != nil {
		return budget, err
	}
	openingW, openingH, openingC, err := a.cloudInventory(layout, before)
	if err != nil {
		return budget, err
	}
	closingW, closingH, closingC, err := a.cloudInventory(layout, after)
	if err != nil {
		return budget, err
	}
	cloudLiquid, cloudIce, err := cloudBoundary(ctx)
	if err != nil {
		return budget, err
	}
	budget.Water, err = ledger(openingW, closingW, sum(cloudLiquid, cloudIce))
	if err != nil {
		return budget, fmt.Errorf("V3 closed-world water: %w", err)
	}
	budget.Heat, err = ledger(openingH, closingH, difference(difference(&radiationIn, &radiationOut), new(big.Int).Mul(cloudIce, number(latentFusion))))
	if err != nil {
		return budget, fmt.Errorf("V3 whole enthalpy: %w", err)
	}
	var assimilation, respiration big.Int
	for i, old := range before.Dry {
		f := t.FinalDry.Flora[i]
		next := after.Dry[i].Flora
		if f.State != next || t.FinalDry.Cells[i].Flora != next {
			return budget, fmt.Errorf("V3 plant state mismatch")
		}
		v := f.Flux
		for _, k := range []int64{v.AssimilationKgC, v.TurnoverKgC, v.RespirationKgC, v.AutotrophicRespirationKgC, v.DetritusRespirationKgC} {
			if k < 0 {
				return budget, fmt.Errorf("V3 negative plant process")
			}
		}
		if err := same("live carbon", number(next.LiveKgC), sum(number(old.Flora.LiveKgC), number(v.AssimilationKgC), number(-v.TurnoverKgC), number(-v.AutotrophicRespirationKgC))); err != nil {
			return budget, err
		}
		if err := same("detritus carbon", number(next.DetritusKgC), sum(number(old.Flora.DetritusKgC), number(v.TurnoverKgC), number(-v.DetritusRespirationKgC))); err != nil {
			return budget, err
		}
		if err := same("two respiration sources", number(v.RespirationKgC), sum(number(v.AutotrophicRespirationKgC), number(v.DetritusRespirationKgC))); err != nil {
			return budget, err
		}
		assimilation.Add(&assimilation, number(v.AssimilationKgC))
		respiration.Add(&respiration, number(v.RespirationKgC))
	}
	budget.Flora, err = ledger(openingC, closingC, difference(&assimilation, &respiration))
	if err != nil {
		return budget, err
	}
	budget.Process = map[string]string{"water.external_in_kg": "0", "water.external_out_kg": "0", "water.requested_positive_evap_kg": rawEvap.String(), "water.actual_positive_evap_kg": paidEvap.String(), "water.actual_rain_kg": rain.String(), "water.actual_snow_kg": snow.String(), "water.actual_dew_kg": dew.String(), "heat.absorbed_radiation_j": radiationIn.String(), "heat.outgoing_radiation_j": radiationOut.String(), "flora.assimilation_kg_c": assimilation.String(), "flora.respiration_kg_c": respiration.String(), "wet.component_count": fmt.Sprint(len(wet.Components)), "wet.accepted_posts": fmt.Sprint(wet.Accepted), "wet.rejected_posts": fmt.Sprint(wet.Rejected)}
	for _, p := range []struct {
		name            string
		request, actual *big.Int
	}{{"rain", &rawRain, &rain}, {"snow", &rawSnow, &snow}, {"dew", &rawDew, &dew}, {"positive_evap", &rawEvap, &paidEvap}} {
		unmet := difference(p.request, p.actual)
		if unmet.Sign() < 0 {
			return budget, fmt.Errorf("V3 audit: actual %s exceeded independently integrated request", p.name)
		}
		budget.Process["water.requested_"+p.name+"_kg"] = p.request.String()
		budget.Process["water.unmet_"+p.name+"_kg"] = unmet.String()
	}
	type wetClass struct {
		area big.Int
		p    pools
	}
	classes := map[wetstep.SupportClass]*wetClass{wetstep.CertifiedOpen: {}, wetstep.UnknownClosed: {}, wetstep.UnderFixedShelf: {}}
	for i, s := range a.wet.nodes {
		x := classes[s.Class]
		x.area.Add(&x.area, number(s.AreaM2))
		p := stockPools(after.Wet.Nodes[i])
		x.p.add(&p)
	}
	for class, x := range classes {
		name := "certified_open"
		if class == wetstep.UnknownClosed {
			name = "unknown_closed"
		} else if class == wetstep.UnderFixedShelf {
			name = "under_fixed_shelf"
		}
		base := "wet." + name + "."
		budget.Process[base+"area_m2"] = x.area.String()
		budget.Process[base+"liquid_kg"] = x.p.mass[liquidPool].String()
		budget.Process[base+"modeled_saline_ice_kg"] = x.p.mass[icePool].String()
		budget.Process[base+"floating_snow_kg"] = x.p.mass[snowPool].String()
		budget.Process[base+"iceberg_kg"] = x.p.mass[icebergPool].String()
		budget.Process[base+"enthalpy_j"] = x.p.enthalpy().String()
	}
	budget.Process["cloud.internal_core_liquid_in_kg"] = cloudLiquid.String()
	budget.Process["cloud.internal_core_solid_in_kg"] = cloudIce.String()
	return budget, nil
}
