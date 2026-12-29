package v3audit

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

type WetComponent struct {
	// Nodes are the actual face-connected supports. Isolated/unknown and
	// under-shelf nodes each remain their own component, even if labels match.
	Nodes       []int
	Water, Heat model.Ledger
}

type WetBoundary struct {
	Node               int
	WaterKg, EnthalpyJ string
	// Order: liquid, salt ice, floating snow, iceberg. These preserve the
	// distinction between snow arrival and saline phase conversion.
	MassKg, SensibleJ [4]string
}

type WetReport struct {
	Water, Heat        model.Ledger
	Components         []WetComponent
	Boundary           []WetBoundary
	Accepted, Rejected int
}

// CheckWet reconstructs each physical pool from the pristine cut, the full
// submitted posting sequence, explicit phase windows and actual graph faces.
// It deliberately ignores result.Basins. No stock difference is relabelled
// as an unreported source, and no floating mass travels on a liquid face.
//
// This is an accounting/support checker, not an independent pressure or
// heat PDE solver. It validates finite fractional carries, but cannot
// regenerate those carries or donor-limit gross histories from daily nets.
func (a *WetAuditor) CheckWet(before wetstep.State, submitted []wetstep.Posting, windows []wetstep.PhaseWindow, result wetstep.Result, seconds int64) (WetReport, error) {
	var report WetReport
	if seconds <= 0 || seconds > 86_400 {
		return report, fmt.Errorf("V3 audit: wet interval is not within one day")
	}
	if err := a.checkState(before); err != nil {
		return report, err
	}
	if err := a.checkState(result.State); err != nil {
		return report, err
	}
	stocks, boundary, err := a.applyPosts(before, submitted, result.Postings)
	if err != nil {
		return report, err
	}
	if err := a.applyPhases(stocks, result.Postings, windows, result.Phases); err != nil {
		return report, err
	}
	if len(result.PressureFaces) != len(a.faces) || len(result.HeatFaces) != len(a.faces) || len(result.HeadM) != len(a.nodes) {
		return report, fmt.Errorf("V3 audit: actual wet face/node receipt shape changed")
	}
	if result.PressureSubsteps != int((seconds+10_799)/10_800) || result.HeatIterations < 0 || !finiteNonnegative(result.PressureResidualM) || !finiteNonnegative(result.MaxSettlementHeadGapM) {
		return report, fmt.Errorf("V3 audit: invalid wet substep or convergence diagnostic")
	}
	for i, face := range a.faces {
		p, h := result.PressureFaces[i], result.HeatFaces[i]
		if p.From != face.From || p.To != face.To || h.From != face.From || h.To != face.To {
			return report, fmt.Errorf("V3 audit: wet face %d changed true node identity/orientation", i)
		}
		if p.GrossLiquidKg < 0 || p.DonorLimitedKg < 0 {
			return report, fmt.Errorf("V3 audit: negative gross/denied mass at face %d", i)
		}
		absNet := new(big.Int).Abs(number(p.NetLiquidKg))
		if absNet.Cmp(number(p.GrossLiquidKg)) > 0 || new(big.Int).And(difference(number(p.GrossLiquidKg), number(p.NetLiquidKg)), number(1)).Sign() != 0 {
			return report, fmt.Errorf("V3 audit: impossible whole-kg pressure net/gross at face %d", i)
		}
		if p.GrossLiquidKg == 0 && joules(p.LiquidSensibleJ).Sign() != 0 {
			return report, fmt.Errorf("V3 audit: carried sensible heat without liquid movement at face %d", i)
		}
		// Positive net leaves From. Signed sensible enthalpy is independent
		// of the mass sign, so do not silently absolute-value cold parcels.
		stocks[p.From].mass[liquidPool].Sub(&stocks[p.From].mass[liquidPool], number(p.NetLiquidKg))
		stocks[p.To].mass[liquidPool].Add(&stocks[p.To].mass[liquidPool], number(p.NetLiquidKg))
		j := joules(p.LiquidSensibleJ)
		stocks[p.From].heat[liquidPool].Sub(&stocks[p.From].heat[liquidPool], j)
		stocks[p.To].heat[liquidPool].Add(&stocks[p.To].heat[liquidPool], j)
	}
	// Pressure must already be payable without heat-only mixing lending it
	// material/absolute heat. Intermediate substeps are not in this receipt.
	for i := range stocks {
		if err := validatePools(a.nodes[i], &stocks[i]); err != nil {
			return report, fmt.Errorf("V3 audit post-pressure node %d: %w", i, err)
		}
	}
	for _, h := range result.HeatFaces {
		j := joules(h.J)
		stocks[h.From].heat[liquidPool].Sub(&stocks[h.From].heat[liquidPool], j)
		stocks[h.To].heat[liquidPool].Add(&stocks[h.To].heat[liquidPool], j)
	}
	for i, n := range result.State.Nodes {
		got := stockPools(n)
		if err := comparePools(fmt.Sprintf("wet final node %d", i), &got, &stocks[i]); err != nil {
			return report, err
		}
		// The pressure head uses actual buoyant mass, including separate
		// snow and iceberg owners; fixed shelf is not a floating load.
		load := got.water()
		load.Sub(load, multiply(a.nodes[i].AreaM2, 50_000))
		numerator, _ := new(big.Float).SetInt(load).Float64()
		wantHead := numerator / (1000 * float64(a.nodes[i].AreaM2))
		if math.IsNaN(result.HeadM[i]) || math.IsInf(result.HeadM[i], 0) || math.Abs(result.HeadM[i]-wantHead) > 1e-12*max(1, math.Abs(wantHead)) {
			return report, fmt.Errorf("V3 audit: head at node %d is not its actual supported material load", i)
		}
	}
	components := a.components()
	var allBefore, allAfter, allBoundary pools
	for _, nodes := range components {
		var opening, closing, paid pools
		for _, n := range nodes {
			p, q := stockPools(before.Nodes[n]), stockPools(result.State.Nodes[n])
			opening.add(&p)
			closing.add(&q)
			paid.add(&boundary[n])
		}
		w, e, err := wetLedgers(&opening, &closing, &paid)
		if err != nil {
			return report, fmt.Errorf("V3 audit connected supports %v: %w", nodes, err)
		}
		report.Components = append(report.Components, WetComponent{Nodes: nodes, Water: w, Heat: e})
		allBefore.add(&opening)
		allAfter.add(&closing)
		allBoundary.add(&paid)
	}
	report.Water, report.Heat, err = wetLedgers(&allBefore, &allAfter, &allBoundary)
	if err != nil {
		return report, err
	}
	for i := range boundary {
		b := WetBoundary{Node: i, WaterKg: boundary[i].water().String(), EnthalpyJ: boundary[i].enthalpy().String()}
		for k := range b.MassKg {
			b.MassKg[k] = boundary[i].mass[k].String()
			b.SensibleJ[k] = boundary[i].heat[k].String()
		}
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

func finiteNonnegative(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }

func wetLedgers(opening, closing, paid *pools) (model.Ledger, model.Ledger, error) {
	w, err := ledger(opening.water(), closing.water(), paid.water())
	if err != nil {
		return w, model.Ledger{}, fmt.Errorf("wet material: %w", err)
	}
	e, err := ledger(opening.enthalpy(), closing.enthalpy(), paid.enthalpy())
	if err != nil {
		return w, e, fmt.Errorf("wet sensible plus solid phase enthalpy: %w", err)
	}
	return w, e, nil
}

func ledger(opening, closing, signedIn *big.Int) (model.Ledger, error) {
	in, out := new(big.Int), new(big.Int)
	if signedIn.Sign() >= 0 {
		in.Set(signedIn)
	} else {
		out.Neg(signedIn)
	}
	residual := difference(difference(closing, opening), signedIn)
	l := model.Ledger{Opening: opening.String(), Closing: closing.String(), In: in.String(), Out: out.String(), Residual: residual.String()}
	if residual.Sign() != 0 {
		return l, fmt.Errorf("exact residual %s", residual)
	}
	return l, nil
}

func (a *WetAuditor) components() [][]int {
	edges := make([][]int, len(a.nodes))
	for _, f := range a.faces {
		edges[f.From] = append(edges[f.From], f.To)
		edges[f.To] = append(edges[f.To], f.From)
	}
	seen := make([]bool, len(a.nodes))
	var groups [][]int
	for root := range a.nodes {
		if seen[root] {
			continue
		}
		queue := []int{root}
		seen[root] = true
		for head := 0; head < len(queue); head++ {
			for _, next := range edges[queue[head]] {
				if !seen[next] {
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
		groups = append(groups, queue)
	}
	return groups
}
