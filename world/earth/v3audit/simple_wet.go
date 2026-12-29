package v3audit

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

// CheckWetSimple independently replays typed local events and actual paired
// edges. result.Basins is intentionally never read. Grants must additionally
// pass CheckSimpleThermalSources against original surface journals at binding.
// No production Step, rebalance, phase, drift, or WideJ helper is an oracle.
func (a *WetAuditor) CheckWetSimple(before wetstep.State, posts []wetstep.Posting, windows []wetstep.PhaseWindow, grants []wetstep.SimpleContactGrant, result wetstep.Result, seconds int64) (SimpleWetReport, error) {
	var report SimpleWetReport
	if seconds != 86400 {
		return report, fmt.Errorf("V3 simple audit: one complete native day is required")
	}
	if err := a.checkSimpleState(before); err != nil {
		return report, err
	}
	if err := a.checkSimpleState(result.State); err != nil {
		return report, err
	}
	stocks, boundary, cursor, err := a.applySimplePosts(before, posts, result.Postings, result.SimpleFlotation, true)
	if err != nil {
		return report, err
	}
	if err := a.applySimplePhases(stocks, result.Postings, windows, result.Phases, result.SimpleFlotation, &cursor); err != nil {
		return report, err
	}
	if err := a.applySimpleContacts(stocks, result.Postings, grants, result.SimplePhases, result.DeferredSimpleContacts); err != nil {
		return report, err
	}
	if err := a.applySimpleIcebergs(stocks, result.Postings, result.IcebergFaces, result.IcebergNoWetExitKg); err != nil {
		return report, err
	}
	if len(result.PressureFaces) != len(a.faces) || len(result.HeatFaces) != len(a.faces) || len(result.HeadM) != len(a.nodes) {
		return report, fmt.Errorf("V3 simple audit: actual pressure/heat face or node shape changed")
	}
	if result.PressureSubsteps != 8 || result.HeatIterations < 0 || !finiteNonnegative(result.PressureResidualM) || !finiteNonnegative(result.MaxSettlementHeadGapM) {
		return report, fmt.Errorf("V3 simple audit: invalid pressure spacing/convergence evidence")
	}
	for i, f := range a.faces {
		r, h := result.PressureFaces[i], result.HeatFaces[i]
		if r.From != f.From || r.To != f.To || h.From != f.From || h.To != f.To {
			return report, fmt.Errorf("V3 simple audit: actual wet face %d changed identity/orientation", i)
		}
		if r.GrossLiquidKg < 0 || r.DonorLimitedKg < 0 || r.NetLiquidKg < -r.GrossLiquidKg ||
			r.NetLiquidKg > r.GrossLiquidKg || r.GrossLiquidKg&1 != r.NetLiquidKg&1 {
			return report, fmt.Errorf("V3 simple audit: impossible pressure net/gross kg at face %d", i)
		}
		if r.GrossLiquidKg == 0 && r.LiquidSensibleJ != (model.WideJ{}) {
			return report, fmt.Errorf("V3 simple audit: carried sensible J without any actual liquid movement at face %d", i)
		}
		kg, j := number(r.NetLiquidKg), joules(r.LiquidSensibleJ)
		stocks[r.From].core.mass[liquidPool].Sub(&stocks[r.From].core.mass[liquidPool], kg)
		stocks[r.To].core.mass[liquidPool].Add(&stocks[r.To].core.mass[liquidPool], kg)
		stocks[r.From].core.heat[liquidPool].Sub(&stocks[r.From].core.heat[liquidPool], j)
		stocks[r.To].core.heat[liquidPool].Add(&stocks[r.To].core.heat[liquidPool], j)
	}
	// A heat-only edge cannot make an unpayable pressure transfer payable.
	for i := range stocks {
		if err := validateSimple(a.nodes[i], &stocks[i]); err != nil {
			return report, fmt.Errorf("V3 simple audit post-pressure node %d: %w", i, err)
		}
	}
	for _, h := range result.HeatFaces {
		j := joules(h.J)
		stocks[h.From].core.heat[liquidPool].Sub(&stocks[h.From].core.heat[liquidPool], j)
		stocks[h.To].core.heat[liquidPool].Add(&stocks[h.To].core.heat[liquidPool], j)
	}
	for i, n := range result.State.Nodes {
		got := simpleStockOf(n)
		if err := compareSimple(fmt.Sprintf("Simple final node %d", i), &got, &stocks[i]); err != nil {
			return report, err
		}
		// All FIVE pools load pressure once; Proved never loads it a second time.
		load := difference(got.water(), multiply(a.nodes[i].AreaM2, 50000))
		value, _ := new(big.Float).SetInt(load).Float64()
		head := value / (1000 * float64(a.nodes[i].AreaM2))
		if math.IsNaN(result.HeadM[i]) || math.IsInf(result.HeadM[i], 0) || math.Abs(result.HeadM[i]-head) > 1e-12*max(1, math.Abs(head)) {
			return report, fmt.Errorf("V3 simple audit: node %d head is not actual five-pool supported load", i)
		}
	}
	var allBefore, allAfter, allBoundary simpleStock
	for _, nodes := range a.components() {
		var opening, closing, paid simpleStock
		for _, node := range nodes {
			a0, z0 := simpleStockOf(before.Nodes[node]), simpleStockOf(result.State.Nodes[node])
			opening.add(&a0)
			closing.add(&z0)
			paid.add(&boundary[node])
		}
		w, err := ledger(opening.water(), closing.water(), paid.water())
		if err != nil {
			return report, fmt.Errorf("V3 simple audit connected-support water: %w", err)
		}
		h, err := ledger(opening.enthalpy(), closing.enthalpy(), paid.enthalpy())
		if err != nil {
			return report, fmt.Errorf("V3 simple audit connected-support enthalpy: %w", err)
		}
		report.Components = append(report.Components, WetComponent{Nodes: nodes, Water: w, Heat: h})
		allBefore.add(&opening)
		allAfter.add(&closing)
		allBoundary.add(&paid)
	}
	report.Water, err = ledger(allBefore.water(), allAfter.water(), allBoundary.water())
	if err != nil {
		return report, err
	}
	report.Heat, err = ledger(allBefore.enthalpy(), allAfter.enthalpy(), allBoundary.enthalpy())
	if err != nil {
		return report, err
	}
	if len(boundary) != 0 {
		report.Boundary = make([]SimpleWetBoundary, 0, len(boundary))
	}
	for i := range boundary {
		b := SimpleWetBoundary{Node: i, WaterKg: boundary[i].water().String(), EnthalpyJ: boundary[i].enthalpy().String()}
		for k := 0; k < 4; k++ {
			b.MassKg[k] = boundary[i].core.mass[k].String()
			b.SensibleJ[k] = boundary[i].core.heat[k].String()
		}
		b.MassKg[4] = boundary[i].detached.String()
		b.SensibleJ[4] = boundary[i].cold.String()
		report.Boundary = append(report.Boundary, b)
	}
	for _, r := range result.Postings {
		if r.Accepted {
			report.Accepted++
		} else {
			report.Rejected++
		}
	}
	return report, nil
}
