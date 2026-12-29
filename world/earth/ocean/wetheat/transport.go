// Package wetheat diffuses sensible heat between liquid stores on a
// certified wet graph. It neither connects water bodies nor moves mass.
package wetheat

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

// DiffusivityM2PerSecond is the slab mixing parameter used in the old
// fixed-layer model, not a prescribed ocean current or a fit to SST.
const DiffusivityM2PerSecond = 1_000

// FaceData records net sensible joules over the step. Positive J leaves
// From and enters To; face orientation and order match the supplied graph.
type FaceData struct {
	From, To int
	J        model.WideJ
}

type Solver struct {
	areas []int64
	faces []faceGeometry
}

type faceGeometry struct {
	from, to        int
	areaRate        big.Rat // K × wet width / center or channel distance, m²/s
	sectionCapKgM2  big.Rat // 50 m reference layer, reduced by a certified sill
	areaRateFloat   float64
	sectionCapFloat float64
}

// New accepts the same unaugmented point graph as freesurface.New. The
// caller owns the geographic evidence for those faces.
func New(nodes []freesurface.Node, faces []freesurface.Face) (*Solver, error) {
	return NewBound(nodes, faces, "")
}

// NewBound consumes a previously verified graph; a certified channel must
// carry the same bound topology identity used for the pressure solver.
func NewBound(nodes []freesurface.Node, faces []freesurface.Face, topologyManifestSHA string) (*Solver, error) {
	if _, err := freesurface.NewBound(nodes, faces, topologyManifestSHA); err != nil {
		return nil, fmt.Errorf("wet heat geometry: %w", err)
	}
	s := &Solver{areas: make([]int64, len(nodes)), faces: make([]faceGeometry, len(faces))}
	for i, node := range nodes {
		s.areas[i] = node.AreaM2
	}
	rho := big.NewRat(freesurface.FreshwaterDensityKgM3, 1)
	for i, face := range faces {
		g := &s.faces[i]
		g.from, g.to = face.From, face.To
		// Use the same binary spherical face coefficient as fixed marine.
		// Below this boundary the CFL proof and joules use exact arithmetic.
		rate := DiffusivityM2PerSecond * face.WetLengthM / face.DistanceM
		if rate <= 0 || g.areaRate.SetFloat64(rate) == nil {
			return nil, fmt.Errorf("wet heat: nonpositive or unrepresentable rate on face %d", i)
		}
		g.areaRateFloat = rate
		g.sectionCapKgM2.SetInt64(freesurface.EffectiveDepthM * freesurface.FreshwaterDensityKgM3)
		if face.ChannelEvidenceID != "" {
			sill := new(big.Rat).SetFloat64(face.SillWetDepthM)
			sill.Mul(sill, rho)
			if sill.Cmp(&g.sectionCapKgM2) < 0 {
				g.sectionCapKgM2.Set(sill)
			}
		}
		g.sectionCapFloat, _ = g.sectionCapKgM2.Float64()
	}
	return s, nil
}

type faceStep struct {
	numerator, denominator big.Int
	net                    big.Int
}

// Step holds the opening liquid masses fixed and mixes their signed sensible
// heat relative to 0°C. Each simultaneous Euler substep satisfies the exact
// finite-volume bound dt * sum(G)/C <= 1. A face truncates the signed flux to
// whole joules once; the same integer is applied to both endpoints.
func (s *Solver) Step(liquid []freesurface.NodeState, seconds int64) ([]model.WideJ, []FaceData, int, error) {
	if len(liquid) != len(s.areas) || seconds < 0 {
		return nil, nil, 0, fmt.Errorf("wet heat: wrong stock count or negative duration")
	}
	heat, next, masses := make([]big.Int, len(liquid)), make([]big.Int, len(liquid)), make([]big.Int, len(liquid))
	for i, state := range liquid {
		// Validate the signed reference enthalpy, but do not use the
		// resulting rounded temperature to compute any heat transfer.
		if _, err := freesurface.SeaTemperatureMK(state.LiquidKg, state.LiquidSensibleJ); err != nil {
			return nil, nil, 0, fmt.Errorf("wet heat: invalid liquid stock %d: %w", i, err)
		}
		heat[i].Set(state.LiquidSensibleJ.BigInt())
		masses[i].SetInt64(state.LiquidKg)
	}
	stencil, cuts, err := s.plan(liquid, seconds)
	if err != nil {
		return nil, nil, 0, err
	}
	var flux, product big.Int
	for substep := 0; substep < cuts; substep++ {
		for i := range heat {
			next[i].Set(&heat[i])
		}
		for i := range s.faces {
			face := &s.faces[i]
			w := &stencil[i]
			if w.numerator.Sign() == 0 {
				continue
			}
			// G = cp × swept liquid mass rate. T_i − T_j =
			// (H_i/L_i − H_j/L_j)/cp. The shared cp cancels without
			// treating unequal liquid depths as equal thermal capacities.
			flux.Mul(&heat[face.from], &masses[face.to])
			product.Mul(&heat[face.to], &masses[face.from])
			flux.Sub(&flux, &product)
			flux.Mul(&flux, &w.numerator).Quo(&flux, &w.denominator)
			next[face.from].Sub(&next[face.from], &flux)
			next[face.to].Add(&next[face.to], &flux)
			w.net.Add(&w.net, &flux)
		}
		heat, next = next, heat
	}
	out, receipts := make([]model.WideJ, len(liquid)), make([]FaceData, len(s.faces))
	for i := range heat {
		j, err := model.WideJFromBig(&heat[i])
		if err != nil {
			return nil, nil, 0, fmt.Errorf("wet heat: closing store %d: %w", i, err)
		}
		out[i] = j
	}
	for i := range s.faces {
		face := &s.faces[i]
		j, err := model.WideJFromBig(&stencil[i].net)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("wet heat: face %d: %w", i, err)
		}
		receipts[i] = FaceData{From: face.from, To: face.to, J: j}
	}
	return out, receipts, cuts, nil
}

func (s *Solver) plan(liquid []freesurface.NodeState, seconds int64) ([]faceStep, int, error) {
	columnMass := make([]big.Rat, len(liquid))
	stencil := make([]faceStep, len(s.faces))
	outgoing := make([]big.Rat, len(liquid))
	for i, state := range liquid {
		columnMass[i].SetFrac64(state.LiquidKg, s.areas[i])
	}
	elapsed := big.NewRat(seconds, 1)
	var swept, term, mass, maximum big.Rat
	var areaMass big.Int
	for i := range s.faces {
		face := &s.faces[i]
		section := &face.sectionCapKgM2
		for _, j := range [...]int{face.from, face.to} {
			if columnMass[j].Cmp(section) < 0 {
				section = &columnMass[j]
			}
		}
		// Zero liquid means zero cross section and no temperature to mix.
		if section.Sign() == 0 {
			continue
		}
		swept.Mul(section, &face.areaRate).Mul(&swept, elapsed)
		w := &stencil[i]
		w.numerator.Set(swept.Num())
		w.denominator.Set(swept.Denom())
		for _, j := range [...]int{face.from, face.to} {
			kg := liquid[j].LiquidKg
			term.Quo(&swept, mass.SetInt64(kg))
			outgoing[j].Add(&outgoing[j], &term)
			w.denominator.Mul(&w.denominator, areaMass.SetInt64(kg))
		}
	}
	for i := range outgoing {
		if outgoing[i].Cmp(&maximum) > 0 {
			maximum.Set(&outgoing[i])
		}
	}
	var count, remainder big.Int
	count.QuoRem(maximum.Num(), maximum.Denom(), &remainder)
	if remainder.Sign() != 0 {
		count.Add(&count, big.NewInt(1))
	}
	if !count.IsInt64() || count.Int64() > int64(math.MaxInt) {
		return nil, 0, fmt.Errorf("wet heat: stable substep count is not representable")
	}
	cuts := max(1, int(count.Int64()))
	count.SetInt64(int64(cuts))
	for i := range stencil {
		if stencil[i].numerator.Sign() != 0 {
			stencil[i].denominator.Mul(&stencil[i].denominator, &count)
		}
	}
	return stencil, cuts, nil
}
