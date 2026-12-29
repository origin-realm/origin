// Copyright (c) 2018 MITgcm Developers and Contributors. See LICENSE.MITgcm.
// Adapted from MITgcm 7a34ab66: calc_phi_hyd.F and calc_grad_phi_hyd.F.

package dyn

import (
	"github.com/origin-realm/origin/seshat/nearest"
)

const (
	standardPressure = 100000
	airHeatCapacity  = 1004
	kappa            = 2.0 / 7.0
)

var (
	pressureFaces = [nz + 1]float64{100000, 90000, 65000, 35000, 15000, 0}
	refTheta      = [nz]float64{281.089, 289.321, 307.191, 331.377, 432.413}
)

type hydrostaticWeights struct {
	lower, upper []float64
	face         []float64
}

func newHydrostaticWeights(spec caseSpec) hydrostaticWeights {
	nz := spec.levels()
	center := make([]float64, nz)
	for k := range center {
		p := 0.5 * (spec.faces[k] + spec.faces[k+1])
		center[k] = nearest.Pow(p/standardPressure, kappa)
	}
	weights := hydrostaticWeights{make([]float64, nz), make([]float64, nz), make([]float64, spec.cells())}
	weights.lower[0] = airHeatCapacity * (1 - center[0])
	for k := 1; k < nz; k++ {
		half := (airHeatCapacity * (center[k-1] - center[k])) * 0.5
		weights.lower[k] = half
		weights.upper[k-1] = half
	}
	weights.upper[nz-1] = airHeatCapacity * center[nz-1]
	return weights
}

// hydrostatic computes the geopotential anomaly at tracer centers (m²/s²).
// HS94 has no topography, no vapor and the first cell is full. At the initial
// momentum step the surface pressure and surface geopotential anomalies are zero.
func (weights hydrostaticWeights) hydrostatic(spec caseSpec, theta, phi []float64) {
	face := weights.face
	clear(face)
	cellCount := spec.cells()
	centerPressure := float64(0.5 * (spec.faces[0] + spec.faces[1]))
	surfaceDepth := spec.faces[0] - centerPressure
	surfaceWeight := (surfaceDepth * (1 / surfaceDepth)) * weights.lower[0]
	for k := range spec.layers {
		lowerWeight := weights.lower[k]
		if k == 0 {
			lowerWeight = surfaceWeight
		}
		for cell := range face {
			idx := k*cellCount + cell
			anomaly := theta[idx] - spec.refTheta[k]
			phi[idx] = face[cell] + float64(lowerWeight*anomaly)
			face[cell] = phi[idx] + float64(weights.upper[k]*anomaly)
		}
	}
}
