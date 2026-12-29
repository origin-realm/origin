package v3audit

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
)

const vaporization = int64(2_500_000)

func energy(e model.Energy, area int64) *big.Int {
	return auditwhole.EnergyUnchecked(e, area)
}
func canonical(e model.Energy, area int64) bool { return area > 0 && e.RemJ >= 0 && e.RemJ < area }
func dryEnergy(h v3.DryHeat, area int64) *big.Int {
	return sum(energy(h.Air, area), energy(h.Land, area), energy(h.FixedIce, area))
}
func parcelH(p water.IceSupportParcel) *big.Int {
	return difference(joules(p.ColdJ), multiply(p.Kg, latentFusion))
}
func validSolid(p water.IceSupportParcel) bool {
	if p.Kg < 0 || joules(p.ColdJ).Sign() > 0 || (p.Kg == 0 && p.ColdJ != (model.WideJ{})) {
		return false
	}
	return p.Kg == 0 || sum(new(big.Int).Mul(joules(p.ColdJ), number(1000)), multiply(p.Kg, iceCp*referenceMK)).Sign() > 0
}

// Audit implements v3.Operators.Audit. It consumes only the common immutable
// cut, raw forcing and explicit source/face receipts. It never invokes the
// producer's Compute, source Resolve, budget or physical solvers.
func (a *Auditor) Audit(layout model.Grid, before, after v3.State, forcing []model.Forcing, drivers []model.V2Drivers, t v3.Trace) (model.Budget, error) {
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
	if err := a.wet.CheckQuote(before.Wet, t.Prepared.LocalPosts, t.LocalQuote); err != nil {
		return budget, err
	}
	if len(t.SubmittedPosts) < len(t.Prepared.LocalPosts) || !slices.Equal(t.SubmittedPosts[:len(t.Prepared.LocalPosts)], t.Prepared.LocalPosts) {
		return budget, fmt.Errorf("V3 audit: paid opening quote is not final transaction prefix")
	}
	wet, err := a.wet.CheckWet(before.Wet, t.SubmittedPosts, t.Plan.Phases, t.Wet, 86_400)
	if err != nil {
		return budget, err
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
	cond, err := a.checkCondensation(layout, before, after, t, sites)
	if err != nil {
		return budget, err
	}
	for _, q := range cond {
		rain.Add(&rain, number(q.RainKg))
		snow.Add(&snow, number(q.SnowKg))
		dew.Add(&dew, number(q.DewKg))
	}
	if err := a.checkIce(layout, before, after, t, sites); err != nil {
		return budget, err
	}
	if err := a.checkTerrain(layout, before, after, t, sites); err != nil {
		return budget, err
	}
	openingW, openingH, openingC, err := a.inventory(layout, before)
	if err != nil {
		return budget, err
	}
	closingW, closingH, closingC, err := a.inventory(layout, after)
	if err != nil {
		return budget, err
	}
	budget.Water, err = ledger(openingW, closingW, new(big.Int))
	if err != nil {
		return budget, fmt.Errorf("V3 closed-world water: %w", err)
	}
	budget.Heat, err = ledger(openingH, closingH, difference(&radiationIn, &radiationOut))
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
	return budget, nil
}

func sameWet(a, b wetstep.State) bool {
	return a.Scheme == b.Scheme && a.GraphSHA256 == b.GraphSHA256 && a.RouteSHA256 == b.RouteSHA256 && slices.Equal(a.Nodes, b.Nodes) && slices.Equal(a.PressureRemainderKg, b.PressureRemainderKg)
}

func (a *Auditor) inventory(layout model.Grid, s v3.State) (*big.Int, *big.Int, *big.Int, error) {
	w, h, c := new(big.Int), new(big.Int), new(big.Int)
	for i, d := range s.Dry {
		w.Add(w, sum(number(d.VaporKg), number(d.Water.SoilLiquidKg), number(d.Water.Snow.Kg)))
		h.Add(h, sum(dryEnergy(d.Heat, layout.Cells[i].AreaM2), multiply(d.VaporKg, vaporization), parcelH(d.Water.Snow)))
		c.Add(c, sum(number(d.Flora.LiveKgC), number(d.Flora.DetritusKgC)))
	}
	for _, n := range s.Wet.Nodes {
		p := stockPools(n)
		w.Add(w, p.water())
		h.Add(h, p.enthalpy())
	}
	for _, p := range s.Runoff {
		if p.Kg < 0 || (p.Kg == 0 && p.SensibleJ != (model.WideJ{})) {
			return nil, nil, nil, fmt.Errorf("V3 inventory: invalid terrain liquid")
		}
		w.Add(w, number(p.Kg))
		h.Add(h, joules(p.SensibleJ))
	}
	for _, p := range s.Ice {
		if !validSolid(p.Snow) || !validSolid(p.SMB) {
			return nil, nil, nil, fmt.Errorf("V3 inventory: invalid supported solid")
		}
		w.Add(w, sum(number(p.Snow.Kg), number(p.SMB.Kg)))
		h.Add(h, sum(parcelH(p.Snow), parcelH(p.SMB)))
	}
	return w, h, c, nil
}
