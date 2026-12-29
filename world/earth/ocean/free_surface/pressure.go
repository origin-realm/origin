package freesurface

import (
	"fmt"
	"math"
	"slices"
)

// Backward Euler for A*dη/dt = -div(Q), Qij=Gij*(ηi-ηj), with no
// outside edges: (diag(A) + dt*weighted graph Laplacian)*η' = diag(A)*η.
// The positive area diagonals make the matrix SPD, including isolated nodes.
func (s *Solver) solveHead(initial []float64, dt float64) ([]float64, int, float64, error) {
	n := len(initial)
	head := slices.Clone(initial)
	diag, r := make([]float64, n), make([]float64, n)
	direction, image := make([]float64, n), make([]float64, n)
	weights := make([]float64, len(s.faces))
	for i, node := range s.nodes {
		diag[i] = float64(node.AreaM2)
	}
	for i, f := range s.faces {
		w := dt * f.conductance
		if !finite(w) {
			return nil, 0, 0, fmt.Errorf("free surface: pressure coefficient overflow at face %d", i)
		}
		weights[i] = w
		diag[f.From] += w
		diag[f.To] += w
		// Start at opening head. Equal head gives exactly zero residual
		// even with unequal area and awkward floating-point diagonals.
		across := w * (initial[f.From] - initial[f.To])
		r[f.From] -= across
		r[f.To] += across
	}
	var residualDot float64
	for i := range r {
		direction[i] = r[i] / diag[i]
		residualDot += r[i] * direction[i]
	}
	if !finite(residualDot) {
		return nil, 0, 0, fmt.Errorf("free surface: nonfinite opening pressure residual")
	}
	if residualDot == 0 {
		return head, 0, 0, nil
	}
	// A relative linear-solve tolerance, not a tunable physical parameter.
	target := residualDot * s.relativeResidual * s.relativeResidual
	for k := 1; k <= 2*n+32; k++ {
		for j, node := range s.nodes {
			image[j] = float64(node.AreaM2) * direction[j]
		}
		for i, f := range s.faces {
			q := weights[i] * (direction[f.From] - direction[f.To])
			image[f.From] += q
			image[f.To] -= q
		}
		var dirDot float64
		for j, d := range direction {
			dirDot += d * image[j]
		}
		if dirDot <= 0 || !finite(dirDot) {
			break
		}
		alpha := residualDot / dirDot
		var nextDot float64
		for j := range head {
			head[j] += alpha * direction[j]
			r[j] -= alpha * image[j]
			nextDot += r[j] * (r[j] / diag[j])
		}
		if nextDot <= target {
			return head, k, s.checkPressureResidual(initial, head, weights, r), nil
		}
		if !finite(nextDot) {
			break
		}
		beta := nextDot / residualDot
		for j := range direction {
			direction[j] = r[j]/diag[j] + beta*direction[j]
		}
		residualDot = nextDot
	}
	return nil, 0, 0, fmt.Errorf("free surface: pressure solve did not converge on %d nodes", n)
}

func (s *Solver) checkPressureResidual(initial, head, weights, residual []float64) float64 {
	for i, a := range s.nodes {
		residual[i] = float64(a.AreaM2) * (head[i] - initial[i])
	}
	for i, f := range s.faces {
		q := weights[i] * (head[f.From] - head[f.To])
		residual[f.From] += q
		residual[f.To] -= q
	}
	peak := 0.0
	for i, a := range s.nodes {
		peak = max(peak, math.Abs(residual[i])/float64(a.AreaM2))
	}
	return peak
}
