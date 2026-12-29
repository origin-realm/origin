package wetstep

import (
	"cmp"
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
)

// BasinBudget reports the irreducible net source over the proved connected
// support, or the separate unknown/shelf support. Horizontal redistribution
// and local freezing cannot change these sums. Mass terms are decimal kg,
// enthalpy terms are decimal J, and no term is a simulated world exterior.
type BasinBudget struct {
	SourceBasin                                int
	Class                                      SupportClass
	AreaM2                                     int64
	OpeningKg, ClosingKg, NetPaidWetBoundaryKg string
	OpeningH, ClosingH, NetPaidWetBoundaryH    string
	MeanAnomalyChangeMM                        float64
}

type wideBudget struct {
	budget                     BasinBudget
	beginKg, endKg, boundaryKg big.Int
	beginH, endH, boundaryH    big.Int
}

func (s *Solver) audit(prior State, out Result) ([]BasinBudget, error) {
	n := len(prior.Nodes)
	boundaryMass, boundaryH := make([]big.Int, n), make([]big.Int, n)
	horizontalMass, horizontalH := make([]big.Int, n), make([]big.Int, n)
	for _, p := range out.Postings {
		if !p.Accepted {
			continue
		}
		i := p.Node
		boundaryMass[i].Add(&boundaryMass[i], totalMass(p.LiquidKg, p.IceKg, p.IcebergKg, p.FloatingSnowKg))
		boundaryH[i].Add(&boundaryH[i], p.CounterpartHIntoNodeJ.BigInt())
	}
	for i, h := range out.HeatFaces {
		f := out.PressureFaces[i]
		kg, j := big.NewInt(f.NetLiquidKg), f.LiquidSensibleJ.BigInt()
		j.Add(j, h.J.BigInt())
		horizontalMass[f.From].Sub(&horizontalMass[f.From], kg)
		horizontalMass[f.To].Add(&horizontalMass[f.To], kg)
		horizontalH[f.From].Sub(&horizontalH[f.From], j)
		horizontalH[f.To].Add(&horizontalH[f.To], j)
	}
	for _, f := range out.IcebergFaces {
		kg, j := big.NewInt(f.MassKg), f.ColdJ.BigInt()
		j.Sub(j, new(big.Int).Mul(kg, big.NewInt(model.FusionJPerKg)))
		horizontalMass[f.From].Sub(&horizontalMass[f.From], kg)
		horizontalMass[f.To].Add(&horizontalMass[f.To], kg)
		horizontalH[f.From].Sub(&horizontalH[f.From], j)
		horizontalH[f.To].Add(&horizontalH[f.To], j)
	}
	type group struct {
		basin int
		class SupportClass
	}
	groups := make(map[group]*wideBudget)
	for i, a := range prior.Nodes {
		z := out.State.Nodes[i]
		mA := totalMass(a.Column.LiquidKg, a.Column.IceKg, a.IcebergKg, a.FloatingSnowKg)
		mZ := totalMass(z.Column.LiquidKg, z.Column.IceKg, z.IcebergKg, z.FloatingSnowKg)
		mA.Add(mA, big.NewInt(a.DetachedSnowKg))
		mZ.Add(mZ, big.NewInt(z.DetachedSnowKg))
		hA, hZ := totalEnthalpy(a), totalEnthalpy(z)
		var massCheck, jCheck big.Int
		massCheck.Add(mA, &boundaryMass[i]).Add(&massCheck, &horizontalMass[i])
		jCheck.Add(hA, &boundaryH[i]).Add(&jCheck, &horizontalH[i])
		if massCheck.Cmp(mZ) != 0 || jCheck.Cmp(hZ) != 0 {
			return nil, fmt.Errorf("wet step: paired wet ledger does not explain node %d", i)
		}
		support := s.graph.support[i]
		key := group{support.SourceBasin, support.Class}
		b := groups[key]
		if b == nil {
			b = &wideBudget{budget: BasinBudget{SourceBasin: key.basin, Class: key.class}}
			groups[key] = b
		}
		b.budget.AreaM2 += support.AreaM2
		b.beginKg.Add(&b.beginKg, mA)
		b.endKg.Add(&b.endKg, mZ)
		b.boundaryKg.Add(&b.boundaryKg, &boundaryMass[i])
		b.beginH.Add(&b.beginH, hA)
		b.endH.Add(&b.endH, hZ)
		b.boundaryH.Add(&b.boundaryH, &boundaryH[i])
	}
	result := make([]BasinBudget, 0, len(groups))
	for key, b := range groups {
		var deltaMass, deltaH big.Int
		if deltaMass.Sub(&b.endKg, &b.beginKg).Cmp(&b.boundaryKg) != 0 ||
			deltaH.Sub(&b.endH, &b.beginH).Cmp(&b.boundaryH) != 0 {
			return nil, fmt.Errorf("wet step: source basin %d changes beyond its proved boundary", key.basin)
		}
		r := b.budget
		r.OpeningKg, r.ClosingKg, r.NetPaidWetBoundaryKg = b.beginKg.String(), b.endKg.String(), b.boundaryKg.String()
		r.OpeningH, r.ClosingH, r.NetPaidWetBoundaryH = b.beginH.String(), b.endH.String(), b.boundaryH.String()
		r.MeanAnomalyChangeMM, _ = new(big.Rat).SetFrac(&deltaMass, big.NewInt(r.AreaM2)).Float64()
		result = append(result, r)
	}
	slices.SortFunc(result, func(a, b BasinBudget) int {
		if a.Class != b.Class {
			return cmp.Compare(a.Class, b.Class)
		}
		return cmp.Compare(a.SourceBasin, b.SourceBasin)
	})
	return result, nil
}

func totalMass(liquid, ice, iceberg, snow int64) *big.Int {
	total := new(big.Int).Add(big.NewInt(liquid), big.NewInt(ice))
	return total.Add(total, big.NewInt(iceberg)).Add(total, big.NewInt(snow))
}

func totalEnthalpy(n NodeStock) *big.Int {
	h := n.Column.LiquidSensibleJ.BigInt()
	h.Add(h, n.Column.IceSensibleJ.BigInt()).Add(h, n.IcebergSensibleJ.BigInt()).Add(h, n.FloatingSnowSensibleJ.BigInt())
	f := totalMass(0, n.Column.IceKg, n.IcebergKg, n.FloatingSnowKg)
	h.Add(h, n.DetachedSnowSensibleJ.BigInt())
	f.Add(f, big.NewInt(n.DetachedSnowKg))
	return h.Sub(h, f.Mul(f, big.NewInt(model.FusionJPerKg)))
}
