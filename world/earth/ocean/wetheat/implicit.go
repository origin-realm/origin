package wetheat

import (
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

type implicitFace struct {
	sweptKg       float64
	openingJPerKg float64 // From minus To, formed from the exact opening stores.
}

// StepImplicit performs backward-Euler sensible mixing at fixed liquid
// inventory. It solves for increments in specific enthalpy, then settles
// each face once against the exact opening joule stores. Its conserved
// receipts are whole joules even though the solve is in floating point.
func (s *Solver) StepImplicit(liquid []freesurface.NodeState, seconds int64) ([]model.WideJ, []FaceData, int, error) {
	if len(liquid) != len(s.areas) || seconds < 0 {
		return nil, nil, 0, fmt.Errorf("wet heat implicit: wrong stock count or negative duration")
	}
	mass := make([]float64, len(liquid))
	kg, opening := make([]big.Int, len(liquid)), make([]big.Int, len(liquid))
	out, receipts := make([]model.WideJ, len(liquid)), make([]FaceData, len(s.faces))
	for i, state := range liquid {
		if _, err := freesurface.SeaTemperatureMK(state.LiquidKg, state.LiquidSensibleJ); err != nil {
			return nil, nil, 0, fmt.Errorf("wet heat implicit: invalid liquid stock %d: %w", i, err)
		}
		out[i] = state.LiquidSensibleJ
		mass[i] = float64(state.LiquidKg)
		kg[i].SetInt64(state.LiquidKg)
		opening[i].Set(state.LiquidSensibleJ.BigInt())
	}
	for i, f := range s.faces {
		receipts[i] = FaceData{From: f.from, To: f.to}
	}
	if seconds == 0 || len(s.faces) == 0 {
		return out, receipts, 0, nil
	}
	edges, diagonal, rhs, err := s.implicitSystem(mass, kg, opening, seconds)
	if err != nil {
		return nil, nil, 0, err
	}
	delta, iterations, err := s.solveImplicit(mass, diagonal, rhs, edges)
	if err != nil {
		return nil, nil, 0, err
	}
	if iterations == 0 {
		// No representable face divergence on this opening state.
		return out, receipts, iterations, nil
	}

	close := make([]big.Int, len(opening))
	for i := range close {
		close[i].Set(&opening[i])
	}
	for i, face := range s.faces {
		f := edges[i]
		if f.sweptKg == 0 {
			continue
		}
		request := f.sweptKg * (f.openingJPerKg + (delta[face.from] - delta[face.to]))
		j, err := model.RoundWideJ(math.Trunc(request))
		if err != nil {
			return nil, nil, 0, fmt.Errorf("wet heat implicit: invalid face %d amount: %w", i, err)
		}
		receipts[i].J = j
		if j != (model.WideJ{}) {
			whole := j.BigInt()
			close[face.from].Sub(&close[face.from], whole)
			close[face.to].Add(&close[face.to], whole)
		}
	}
	for i := range close {
		j, err := model.WideJFromBig(&close[i])
		if err == nil && j != out[i] {
			_, err = freesurface.SeaTemperatureMK(liquid[i].LiquidKg, j)
		}
		if err != nil {
			return nil, nil, 0, fmt.Errorf("wet heat implicit: invalid closing store %d: %w", i, err)
		}
		out[i] = j
	}
	return out, receipts, iterations, nil
}

func (s *Solver) implicitSystem(mass []float64, kg, opening []big.Int, seconds int64) ([]implicitFace, []float64, []float64, error) {
	edges := make([]implicitFace, len(s.faces))
	diagonal := slices.Clone(mass)
	rhs := make([]float64, len(mass))
	var numerator, other, denominator big.Int
	for i := range s.faces {
		face := &s.faces[i]
		a, b := face.from, face.to
		if mass[a] == 0 || mass[b] == 0 {
			continue
		}
		columnMass := min(face.sectionCapFloat, mass[a]/float64(s.areas[a]), mass[b]/float64(s.areas[b]))
		swept := face.areaRateFloat * columnMass * float64(seconds)
		if math.IsNaN(swept) || math.IsInf(swept, 0) {
			return nil, nil, nil, fmt.Errorf("wet heat implicit: invalid swept mass on face %d", i)
		}

		// The integer cross product avoids cancellation when H/L is equal
		// or nearly equal, including with different masses and joule tails.
		numerator.Mul(&opening[a], &kg[b])
		other.Mul(&opening[b], &kg[a])
		numerator.Sub(&numerator, &other)
		difference := 0.0
		if numerator.Sign() != 0 {
			denominator.Mul(&kg[a], &kg[b])
			n, _ := numerator.Float64()
			d, _ := denominator.Float64()
			difference = n / d
		}
		edges[i] = implicitFace{sweptKg: swept, openingJPerKg: difference}
		diagonal[a] += swept
		diagonal[b] += swept
		rhs[a] -= swept * difference
		rhs[b] += swept * difference
	}
	for i, d := range diagonal {
		if math.IsInf(d, 0) || math.IsInf(rhs[i], 0) || math.IsNaN(rhs[i]) {
			return nil, nil, nil, fmt.Errorf("wet heat implicit: unrepresentable system at node %d", i)
		}
	}
	return edges, diagonal, rhs, nil
}

func (s *Solver) solveImplicit(mass, diagonal, rhs []float64, edges []implicitFace) ([]float64, int, error) {
	delta, direction, image := make([]float64, len(rhs)), make([]float64, len(rhs)), make([]float64, len(rhs))
	residual := slices.Clone(rhs)
	product := preconditionedNorm(residual, diagonal)
	if math.IsNaN(product) || math.IsInf(product, 0) {
		return nil, 0, fmt.Errorf("wet heat implicit: nonfinite opening residual")
	}
	if product == 0 {
		return delta, 0, nil
	}

	const tolerance = 1e-11 // Relative numerical residual, not a model tuning parameter.
	target := product * tolerance * tolerance
	resetDirection := func() {
		for i, d := range diagonal {
			if d > 0 {
				direction[i] = residual[i] / d
			}
		}
	}
	resetDirection()
	for iteration := 1; iteration <= 2*len(rhs)+32; iteration++ {
		s.applyImplicitMatrix(mass, direction, image, edges)
		var quadratic float64
		for i, x := range direction {
			quadratic += x * image[i]
		}
		if quadratic <= 0 || math.IsNaN(quadratic) || math.IsInf(quadratic, 0) {
			break
		}
		alpha := product / quadratic
		for i := range delta {
			delta[i] += alpha * direction[i]
			residual[i] -= alpha * image[i]
		}
		next := preconditionedNorm(residual, diagonal)
		if math.IsNaN(next) || math.IsInf(next, 0) {
			break
		}
		if next <= target {
			// Verify the true residual, not just the recursively updated
			// one. Restart only if floating-point drift exceeds tolerance.
			s.applyImplicitMatrix(mass, delta, image, edges)
			for i := range residual {
				residual[i] = rhs[i] - image[i]
			}
			next = preconditionedNorm(residual, diagonal)
			if next <= target {
				return delta, iteration, nil
			}
			product = next
			resetDirection()
			continue
		}
		beta := next / product
		for i, d := range diagonal {
			if d > 0 {
				direction[i] = residual[i]/d + beta*direction[i]
			}
		}
		product = next
	}
	return nil, 0, fmt.Errorf("wet heat implicit: backward-Euler solve did not converge")
}

func preconditionedNorm(residual, diagonal []float64) float64 {
	var total float64
	for i, r := range residual {
		if diagonal[i] > 0 {
			total += r * (r / diagonal[i])
		}
	}
	return total
}

func (s *Solver) applyImplicitMatrix(mass, in, out []float64, edges []implicitFace) {
	for i, x := range in {
		out[i] = mass[i] * x
	}
	for i, edge := range edges {
		face := &s.faces[i]
		across := edge.sweptKg * (in[face.from] - in[face.to])
		out[face.from] += across
		out[face.to] -= across
	}
}
