package cloudfalloutaudit

import (
	"fmt"
	"maps"
	"math"
	"math/big"
	"reflect"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	flow "github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/v3audit/internal/retainedcloud"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

func decimal(s string) (*big.Int, error) {
	v, ok := new(big.Int).SetString(s, 10)
	if !ok || v.String() != s {
		return nil, fmt.Errorf("C full audit: noncanonical exact process/budget integer")
	}
	return v, nil
}
func wholeLedger(name string, opening, closing, grossIn, grossOut *big.Int) (model.Ledger, error) {
	if grossIn.Sign() < 0 || grossOut.Sign() < 0 {
		return model.Ledger{}, fmt.Errorf("C full audit: negative actual gross %s boundary", name)
	}
	net := difference(grossIn, grossOut)
	in, out := new(big.Int), new(big.Int)
	if net.Sign() >= 0 {
		in.Set(net)
	} else {
		out.Neg(net)
	}
	residual := difference(difference(closing, opening), net)
	if residual.Sign() != 0 {
		return model.Ledger{}, fmt.Errorf("C full audit %s actual residual %s", name, residual)
	}
	return model.Ledger{Opening: opening.String(), Closing: closing.String(), In: in.String(), Out: out.String(), Residual: "0"}, nil
}
func unchangedCore(base, next v3.State) error {
	if base.Day != next.Day || base.RunoffSHA256 != next.RunoffSHA256 || base.IceSupportsSHA256 != next.IceSupportsSHA256 || !reflect.DeepEqual(base.Wet, next.Wet) || !slices.Equal(base.Runoff, next.Runoff) || !slices.Equal(base.Ice, next.Ice) || len(base.Dry) != len(next.Dry) {
		return fmt.Errorf("C full audit: held post-phase changed original water/ice/terrain/wet control or clock")
	}
	for i, b := range base.Dry {
		n := next.Dry[i]
		n.VaporKg = b.VaporKg
		n.Heat.Air = b.Heat.Air
		if n != b {
			return fmt.Errorf("C full audit: held post-phase changed soil/plant/carry/nonair heat")
		}
	}
	return nil
}

// audit is flow.AuditFull. It constructs the NEW world budget from actual
// inventories and independently checked applied processes. result.Budget is
// empty during construction; an existing nonempty receipt is checked exactly.
func (f *fullAuditor) audit(layout model.Grid, before flow.State, result flow.DayResult) (model.Budget, error) {
	var budget model.Budget
	t := result.Trace
	if !reflect.DeepEqual(layout, f.binding.Layout) {
		return budget, fmt.Errorf("C full audit: immutable physical layout changed")
	}
	if err := f.identity(before, result.State, t); err != nil {
		return budget, err
	}
	ctx, totals, err := f.receivers(before, t)
	if err != nil {
		return budget, err
	}
	report, err := f.core.AuditCloudCore(layout, before.Core, t.CoreState, t.Forcing, t.Drivers, t.Core, ctx)
	if err != nil {
		return budget, err
	}
	if err := unchangedCore(t.CoreState, result.State.Core); err != nil {
		return budget, err
	}
	var oldCloudWater, newCloudWater, oldCloudH, newCloudH, condensed, deposited, evaporated, sublimated, airDelta, scheduledLiquid, scheduledSolid, unreceivedLiquid, unreceivedSolid big.Int
	for cell, pc := range t.Cells {
		scheduledLiquid.Add(&scheduledLiquid, num(pc.Fall.Schedule.LiquidKg))
		scheduledSolid.Add(&scheduledSolid, num(pc.Fall.Schedule.IceKg))
		unreceivedLiquid.Add(&unreceivedLiquid, num(pc.Fall.Settled.UnacceptedScheduledLiquidKg))
		unreceivedSolid.Add(&unreceivedSolid, num(pc.Fall.Settled.UnacceptedScheduledIceKg))
		column := f.binding.Columns[cell]
		b := t.CoreState.Dry[cell]
		settled := pc.Fall.Settled
		actual := cloud.ColumnState{VaporKg: b.VaporKg, Sensible: b.Heat.Air, LiquidCloudKg: settled.State.LiquidCloudKg, IceCloudKg: settled.State.IceCloudKg}
		if pc.OrdinaryAir != actual.Sensible || pc.OrdinaryVaporKg != actual.VaporKg {
			return budget, fmt.Errorf("C full audit: held phase borrowed an earlier air/P cut")
		}
		c := cloudc.CellTrace{Cell: cell, Column: column, Before: actual, BeforeAirK: retainedcloud.AirK(column.Geometry, actual.Sensible), AfterAirK: retainedcloud.AirK(column.Geometry, pc.Final.State.Sensible), WindowWitness: pc.WindowWitness, Window: pc.Window, Adjustment: pc.Adjustment, RemainingWindow: pc.RemainingWindow, Offer: pc.Offer, Fallout: pc.RetainedReceipt, Final: pc.Final}
		if err := retainedcloud.CheckCell(layout.Cells[cell].AreaM2, t.OpeningCut, t.CoreStateSHA256, before.Identity.PostAdjustment.WindowRecipeSHA256, c); err != nil {
			return budget, fmt.Errorf("C full audit held cell %d: %w", cell, err)
		}
		if err := CheckFinalCarry(settled, pc.Final, result.State.Carry[cell]); err != nil {
			return budget, err
		}
		if pc.Carry != result.State.Carry[cell] || result.State.Clouds[cell] != (cloudc.Inventory{LiquidKg: pc.Final.State.LiquidCloudKg, IceKg: pc.Final.State.IceCloudKg}) || result.State.Core.Dry[cell].VaporKg != pc.Final.State.VaporKg || result.State.Core.Dry[cell].Heat.Air != pc.Final.State.Sensible {
			return budget, fmt.Errorf("C full audit: actual committed air/cloud/carry differs from final same-cut source state")
		}
		if len(t.Core.FinalTemperature) != len(layout.Cells) {
			return budget, fmt.Errorf("C full audit: original ordinary physical temperature frame missing")
		}
		wantTemp := t.Core.FinalTemperature[cell]
		if wantTemp.AirMK != int32(math.Round(c.BeforeAirK*1000)) {
			return budget, fmt.Errorf("C full audit: ordinary Air diagnostic differs from actual same-B dry column H")
		}
		wantTemp.AirMK = int32(math.Round(c.AfterAirK * 1000))
		if t.FinalTemperature[cell] != wantTemp {
			return budget, fmt.Errorf("C full audit: final temperature used another H(T) or changed an untouched surface")
		}
		oldCloudWater.Add(&oldCloudWater, sum(num(before.Clouds[cell].LiquidKg), num(before.Clouds[cell].IceKg)))
		newCloudWater.Add(&newCloudWater, sum(num(result.State.Clouds[cell].LiquidKg), num(result.State.Clouds[cell].IceKg)))
		oldCloudH.Add(&oldCloudH, product(-lf, before.Clouds[cell].IceKg))
		newCloudH.Add(&newCloudH, product(-lf, result.State.Clouds[cell].IceKg))
		p := pc.Final.Phase
		condensed.Add(&condensed, num(p.CondensedLiquidKg))
		deposited.Add(&deposited, num(p.DepositedIceKg))
		evaporated.Add(&evaporated, num(p.ReEvaporatedLiquidKg))
		sublimated.Add(&sublimated, num(p.SublimatedIceKg))
		j, err := exact(p.SensibleDelta, layout.Cells[cell].AreaM2)
		if err != nil {
			return budget, err
		}
		airDelta.Add(&airDelta, j)
	}
	w0, h0, c0, err := f.core.CloudInventory(layout, before.Core)
	if err != nil {
		return budget, err
	}
	w1, h1, c1, err := f.core.CloudInventory(layout, result.State.Core)
	if err != nil {
		return budget, err
	}
	oldW, err := decimal(w0)
	if err != nil {
		return budget, err
	}
	newW, err := decimal(w1)
	if err != nil {
		return budget, err
	}
	oldH, err := decimal(h0)
	if err != nil {
		return budget, err
	}
	newH, err := decimal(h1)
	if err != nil {
		return budget, err
	}
	oldC, err := decimal(c0)
	if err != nil {
		return budget, err
	}
	newC, err := decimal(c1)
	if err != nil {
		return budget, err
	}
	process := maps.Clone(report.StockBoundary.Process)
	if process == nil {
		return budget, fmt.Errorf("C full audit: independent actual core process trace missing")
	}
	gross := func(key string) (*big.Int, error) {
		v, err := decimal(process[key])
		if err != nil || v.Sign() < 0 {
			return nil, fmt.Errorf("C full audit: missing/negative actual gross %s", key)
		}
		return v, nil
	}
	sw, err := gross("heat.absorbed_radiation_j")
	if err != nil {
		return budget, err
	}
	lw, err := gross("heat.outgoing_radiation_j")
	if err != nil {
		return budget, err
	}
	assimilation, err := gross("flora.assimilation_kg_c")
	if err != nil {
		return budget, err
	}
	respiration, err := gross("flora.respiration_kg_c")
	if err != nil {
		return budget, err
	}
	budget.Water, err = wholeLedger("whole water", sum(oldW, &oldCloudWater), sum(newW, &newCloudWater), new(big.Int), new(big.Int))
	if err != nil {
		return budget, err
	}
	budget.Heat, err = wholeLedger("whole H+LvV-LfSolid+cold", sum(oldH, &oldCloudH), sum(newH, &newCloudH), sw, lw)
	if err != nil {
		return budget, err
	}
	budget.Flora, err = wholeLedger("whole live+detritus carbon", oldC, newC, assimilation, respiration)
	if err != nil {
		return budget, err
	}
	if err := checkSitePayments(t, f.binding, ctx.Residual); err != nil {
		return budget, err
	}
	process["water.external_in_kg"] = "0"
	process["water.external_out_kg"] = "0"
	process["cloud.actual_landed_liquid_kg"] = totals.liquid.String()
	process["cloud.actual_landed_solid_kg"] = totals.ice.String()
	process["water.cloud_credit_rain_kg"] = totals.creditRain.String()
	process["water.cloud_credit_snow_kg"] = totals.creditSnow.String()
	process["water.extra_cloud_rain_kg"] = totals.extraLiquid.String()
	process["water.extra_cloud_snow_kg"] = totals.extraIce.String()
	process["cloud.scheduled_liquid_kg"] = scheduledLiquid.String()
	process["cloud.scheduled_solid_kg"] = scheduledSolid.String()
	process["cloud.unreceived_scheduled_liquid_kg"] = unreceivedLiquid.String()
	process["cloud.unreceived_scheduled_solid_kg"] = unreceivedSolid.String()
	process["cloud.landing_phase_into_core_j"] = new(big.Int).Mul(num(-lf), &totals.ice).String()
	process["cloud.landing_air_latent_j"] = "0"
	process["cloud.blocked_grounded_site_count"] = fmt.Sprint(totals.groundedSites)
	process["cloud.blocked_grounded_cell_count"] = fmt.Sprint(totals.groundedCells)
	process["cloud.blocked_grounded_first_site"] = fmt.Sprint(totals.firstGroundedSite)
	process["cloud.blocked_grounded_first_cell"] = fmt.Sprint(totals.firstGroundedCell)
	process["cloud.blocked_grounded_scheduled_liquid_kg"] = totals.groundedScheduledLiquid.String()
	process["cloud.blocked_grounded_scheduled_solid_kg"] = totals.groundedScheduledSolid.String()
	for _, p := range []struct {
		phase         string
		credit, extra *big.Int
	}{{"rain", &totals.creditRain, &totals.extraLiquid}, {"snow", &totals.creditSnow, &totals.extraIce}} {
		raw, err := gross("water.requested_" + p.phase + "_kg")
		if err != nil {
			return budget, err
		}
		gas, err := gross("water.actual_" + p.phase + "_kg")
		if err != nil {
			return budget, err
		}
		unmet := difference(raw, sum(gas, p.credit))
		if unmet.Sign() < 0 {
			return budget, fmt.Errorf("C full audit: original same-phase request paid twice")
		}
		process["water.vapor_paid_"+p.phase+"_kg"] = gas.String()
		process["water.unmet_"+p.phase+"_kg"] = unmet.String()
		process["water.actual_"+p.phase+"_kg"] = sum(gas, p.credit, p.extra).String()
	}
	for k, v := range map[string]string{"cloud.post_condensed_liquid_kg": condensed.String(), "cloud.post_deposited_solid_kg": deposited.String(), "cloud.post_reevaporated_liquid_kg": evaporated.String(), "cloud.post_sublimated_solid_kg": sublimated.String(), "cloud.post_actual_air_delta_j": airDelta.String(), "cloud.opening_atmospheric_cloud_water_kg": oldCloudWater.String(), "cloud.closing_atmospheric_cloud_water_kg": newCloudWater.String()} {
		process[k] = v
	}
	suffix, err := CarryInventorySHA(result.State.Clouds, result.State.Carry)
	if err != nil {
		return budget, err
	}
	process["cloud.persisted_pool_carry_sha256"] = suffix
	budget.Process = process
	if result.Budget.Water.Opening != "" && !reflect.DeepEqual(result.Budget, budget) {
		return model.Budget{}, fmt.Errorf("C full audit: recorded complete world budget differs from independent reconstruction")
	}
	return budget, nil
}
