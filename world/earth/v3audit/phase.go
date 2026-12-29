package v3audit

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

func (a *WetAuditor) applyPhases(stocks []pools, posts []wetstep.PostingReceipt, windows []wetstep.PhaseWindow, receipts []wetstep.PhaseReceipt) error {
	if len(windows) != len(receipts) {
		return fmt.Errorf("V3 audit: missing/extra local phase receipts")
	}
	used := make(map[int]bool)
	for _, r := range posts {
		if r.Accepted && r.Kind == wetstep.PaidPhase {
			used[r.Node] = true
		}
	}
	for i, w := range windows {
		if w.Node < 0 || w.Node >= len(stocks) || a.nodes[w.Node].Class != wetstep.CertifiedOpen || used[w.Node] || receipts[i].Node != w.Node || w.Limits.FreezeKg < 0 || w.Limits.MeltKg < 0 {
			return fmt.Errorf("V3 audit: local phase %d changed support, order or authority", i)
		}
		used[w.Node] = true
		if err := checkPhase(&stocks[w.Node], w, receipts[i]); err != nil {
			return fmt.Errorf("V3 audit phase node %d: %w", w.Node, err)
		}
		if err := validatePools(a.nodes[w.Node], &stocks[w.Node]); err != nil {
			return err
		}
	}
	return nil
}

// checkPhase uses exact material-specific sensible references, not the
// producer's phase codec, thermal reference helper or funded-mass search.
func checkPhase(stock *pools, w wetstep.PhaseWindow, r wetstep.PhaseReceipt) error {
	old := stock.clone()
	l, ice := old.mass[liquidPool].Int64(), old.mass[icePool].Int64()
	f, m := r.FrozenKg, r.MeltedKg
	if f < 0 || m < 0 || (f != 0 && m != 0) {
		return fmt.Errorf("negative or simultaneous freeze/melt")
	}
	direction := 0
	if l > 0 {
		direction = old.heat[liquidPool].Cmp(liquidAt(l, interfaceMK))
	}
	maximum := int64(0)
	var affordable func(int64) bool
	switch direction {
	case -1:
		maximum = min(w.Limits.FreezeKg, l, math.MaxInt64-ice)
		affordable = func(kg int64) bool {
			left := sum(&old.heat[liquidPool], multiply(kg, latentFusion), negative(iceAt(kg, interfaceMK)))
			return left.Cmp(liquidAt(l-kg, interfaceMK)) <= 0
		}
		if m != 0 {
			return fmt.Errorf("melting with cold liquid")
		}
	case 1:
		maximum = min(w.Limits.MeltKg, ice, math.MaxInt64-l)
		affordable = func(kg int64) bool {
			carried := new(big.Int)
			if kg > 0 {
				carried.Mul(&old.heat[icePool], number(kg))
				carried.Quo(carried, number(ice))
			}
			left := sum(&old.heat[liquidPool], negative(multiply(kg, latentFusion)), carried)
			return left.Cmp(liquidAt(l+kg, interfaceMK)) >= 0
		}
		if f != 0 {
			return fmt.Errorf("freezing with warm liquid")
		}
	default:
		if f != 0 || m != 0 {
			return fmt.Errorf("phase without available liquid temperature window")
		}
	}
	chosen := max(f, m)
	if chosen > maximum || (chosen > 0 && !affordable(chosen)) {
		return fmt.Errorf("phase exceeds material or exact thermal affordability")
	}
	if chosen < maximum && affordable(chosen+1) {
		return fmt.Errorf("phase left a whole affordable kilogram unprocessed")
	}
	carried, thermal, residual := new(big.Int), new(big.Int), new(big.Int)
	if f > 0 {
		normal := iceAt(f, interfaceMK)
		carried.Set(normal)
		left := sum(&old.heat[liquidPool], multiply(f, latentFusion), negative(normal))
		if f == l {
			residual.Set(left)
			carried.Add(carried, residual)
		}
		stock.mass[liquidPool].Sub(&old.mass[liquidPool], number(f))
		stock.mass[icePool].Add(&old.mass[icePool], number(f))
		stock.heat[liquidPool].Set(sum(&old.heat[liquidPool], multiply(f, latentFusion), negative(carried)))
		stock.heat[icePool].Set(sum(&old.heat[icePool], carried))
		thermal.Set(sum(liquidAt(f, interfaceMK), multiply(f, latentFusion), negative(normal)))
	} else if m > 0 {
		carried.Mul(&old.heat[icePool], number(m))
		carried.Quo(carried, number(ice))
		stock.mass[liquidPool].Add(&old.mass[liquidPool], number(m))
		stock.mass[icePool].Sub(&old.mass[icePool], number(m))
		stock.heat[liquidPool].Set(sum(&old.heat[liquidPool], negative(multiply(m, latentFusion)), carried))
		stock.heat[icePool].Set(difference(&old.heat[icePool], carried))
		thermal.Set(sum(carried, negative(multiply(m, latentFusion)), negative(liquidAt(m, interfaceMK))))
	}
	for _, v := range []struct {
		name      string
		got, want *big.Int
	}{
		{"carried ice cold", joules(r.IceSensibleCarriedJ), carried},
		{"thermal phase heat", joules(r.ThermalPhaseJ), thermal},
		{"exhausted-liquid residual", joules(r.UnmixedColdToExhaustedIceJ), residual},
	} {
		if err := same(v.name, v.got, v.want); err != nil {
			return err
		}
	}
	got := stockPools(wetstep.NodeStock{Column: r.State})
	for _, k := range []int{liquidPool, icePool} {
		if err := same(poolNames[k]+" phase kg", &got.mass[k], &stock.mass[k]); err != nil {
			return err
		}
		if err := same(poolNames[k]+" phase J", &got.heat[k], &stock.heat[k]); err != nil {
			return err
		}
	}
	if err := same("phase water", stock.water(), old.water()); err != nil {
		return err
	}
	return same("phase enthalpy", stock.enthalpy(), old.enthalpy())
}
