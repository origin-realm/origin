package freesurface

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

func (s *Solver) settle(prior State, head []float64, dt float64, out *Result) error {
	wanted := make([]int64, len(s.faces))
	for i, f := range s.faces {
		q := f.conductance * (head[f.From] - head[f.To])
		raw := q*dt*FreshwaterDensityKgM3 + prior.FaceRemainderKg[i]
		if !finite(raw) || math.Abs(raw) >= math.Ldexp(1, 63) {
			return fmt.Errorf("free surface: unrepresentable mass request at face %d", i)
		}
		wanted[i] = int64(raw) // One truncation toward zero; signed sub-kg remainder persists.
		out.State.FaceRemainderKg[i] = raw - float64(wanted[i])
		out.Faces[i].RequestedLiquidKg = wanted[i]
		out.Faces[i].RequestedVolumeM3PerS = q
	}

	// Use one opening snapshot for all donors. No node can spend incoming
	// liquid within this solve, or let two edges spend the same near-empty
	// column. The same realized movement supplies the heat-transfer share.
	liquid, heat := make([]big.Int, len(s.nodes)), make([]big.Int, len(s.nodes))
	for i, stock := range prior.Nodes {
		liquid[i].SetInt64(stock.LiquidKg)
		heat[i].Set(stock.LiquidSensibleJ.BigInt())
	}
	for donor, stock := range prior.Nodes {
		var totalDemand, demandPrefix, paidPrefix, heatPrefix big.Int
		var request, paidWater, share, previousHeat big.Int
		for _, face := range s.edges[donor] {
			outward := s.outward(face, donor, wanted[face])
			totalDemand.Add(&totalDemand, request.SetInt64(outward))
		}
		if totalDemand.Sign() == 0 {
			continue
		}
		opening := big.NewInt(stock.LiquidKg)
		totalPaid := &totalDemand
		if totalDemand.Cmp(opening) > 0 {
			totalPaid = opening
		}
		sourceHeat := stock.LiquidSensibleJ.BigInt()
		var alreadyPaidKg int64
		for _, face := range s.edges[donor] {
			want := s.outward(face, donor, wanted[face])
			if want == 0 {
				continue
			}
			demandPrefix.Add(&demandPrefix, request.SetInt64(want))
			paidPrefix.Mul(&demandPrefix, totalPaid).Quo(&paidPrefix, &totalDemand)
			nextPaidKg := paidPrefix.Int64()
			paid := nextPaidKg - alreadyPaidKg
			alreadyPaidKg = nextPaidKg
			if paid != want {
				out.State.FaceRemainderKg[face] = 0 // A capacity limit is not deferred demand.
				out.Faces[face].DonorLimited = true
				out.Faces[face].DonorLimitedKg = want - paid
			}
			if paid == 0 {
				continue
			}
			// Prefix shares partition actual outgoing heat. If the donor is
			// emptied, the last face takes the exact remaining signed joules.
			heatPrefix.Mul(sourceHeat, &paidPrefix).Quo(&heatPrefix, opening)
			share.Sub(&heatPrefix, &previousHeat)
			previousHeat.Set(&heatPrefix)
			target := s.faces[face].To
			sign := int64(1)
			if target == donor {
				target = s.faces[face].From
				sign = -1
			}
			liquid[donor].Sub(&liquid[donor], paidWater.SetInt64(paid))
			liquid[target].Add(&liquid[target], &paidWater)
			heat[donor].Sub(&heat[donor], &share)
			heat[target].Add(&heat[target], &share)
			if sign < 0 {
				share.Neg(&share)
			}
			energy, err := model.WideJFromBig(&share)
			if err != nil {
				return fmt.Errorf("free surface: face %d sensible enthalpy: %w", face, err)
			}
			out.Faces[face].LiquidKg = sign * paid
			out.Faces[face].LiquidSensibleJ = energy
			out.Faces[face].AppliedVolumeM3PerS = float64(sign*paid) / (dt * FreshwaterDensityKgM3)
		}
	}
	for i := range liquid {
		if !liquid[i].IsInt64() || liquid[i].Sign() < 0 || (liquid[i].Sign() == 0 && heat[i].Sign() != 0) {
			return fmt.Errorf("free surface: invalid settled liquid stock %d", i)
		}
		energy, err := model.WideJFromBig(&heat[i])
		if err != nil {
			return fmt.Errorf("free surface: node %d sensible enthalpy: %w", i, err)
		}
		out.State.Nodes[i].LiquidKg = liquid[i].Int64()
		out.State.Nodes[i].LiquidSensibleJ = energy
	}
	return nil
}

func (s *Solver) outward(face, donor int, quantity int64) int64 {
	if s.faces[face].To == donor {
		return max(0, -quantity)
	}
	return max(0, quantity)
}
