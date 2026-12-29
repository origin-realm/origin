package dyn

import (
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
)

const (
	terrainGravity = 9.81 // m/s², same as drymass and the HS94 energy monitor
	dryGasConstant = airHeatCapacity * kappa
)

// The reference internal pressure surfaces are fixed in time but slope with
// the terrain. Only the bottom cell gets the linear free-surface increment.
type terrainGeometry struct {
	height, groundPhi                          []float64
	ratio, xRatio, yRatio, volume, exnerScale  []float64
	baseTheta, thetaOffset, exner, scaledTheta []float64
	isothermalPhi, isoOffset                   []float64
}

func newTerrainGeometry(spec caseSpec, height []float64, temperature float64) *terrainGeometry {
	cells, nz := spec.cells(), spec.levels()
	t := &terrainGeometry{
		height: height, groundPhi: make([]float64, cells), ratio: make([]float64, cells),
		xRatio: make([]float64, cells), yRatio: make([]float64, cells), volume: make([]float64, cells),
		exnerScale: make([]float64, cells),
		baseTheta:  make([]float64, nz*cells), thetaOffset: make([]float64, nz*cells),
		exner: make([]float64, nz*cells), scaledTheta: make([]float64, nz*cells),
		isothermalPhi: make([]float64, nz), isoOffset: make([]float64, nz),
	}
	rt := dryGasConstant * temperature
	for cell, meters := range height {
		t.groundPhi[cell] = terrainGravity * meters
		t.ratio[cell] = math.Exp(-t.groundPhi[cell] / rt)
		t.exnerScale[cell] = nearest.Pow(t.ratio[cell], kappa)
		t.volume[cell] = rt / (standardPressure * t.ratio[cell])
	}
	for j := 0; j < spec.ny; j++ {
		row := j * spec.nx
		for i := 0; i < spec.nx; i++ {
			cell := row + i
			t.xRatio[cell] = 0.5 * (t.ratio[cell] + t.ratio[row+west(i, spec.nx)])
			if j != 0 {
				t.yRatio[cell] = 0.5 * (t.ratio[cell] + t.ratio[cell-spec.nx])
			}
		}
	}
	weights := newHydrostaticWeights(spec)
	var faceOffset float64
	for k := range spec.layers {
		pressureFraction := 0.5 * (spec.faces[k] + spec.faces[k+1]) / standardPressure
		centerExner := nearest.Pow(pressureFraction, kappa)
		base := temperature / centerExner
		anomaly := base - spec.refTheta[k]
		lowerWeight := weights.lower[k]
		if k == 0 {
			depth := spec.faces[0] - 0.5*(spec.faces[0]+spec.faces[1])
			lowerWeight *= depth * (1 / depth)
		}
		t.isoOffset[k] = faceOffset + float64(lowerWeight*anomaly)
		faceOffset = t.isoOffset[k] + float64(weights.upper[k]*anomaly)
		// For p = σ p_e, the isothermal height term above ground is −R T0 log σ.
		// Physical geopotential also includes gh; only its force cancels.
		t.isothermalPhi[k] = -rt * math.Log(pressureFraction)
		for cell, scale := range t.exnerScale {
			index := k*cells + cell
			t.exner[index] = centerExner * scale
			t.baseTheta[index] = temperature / t.exner[index]
			t.thetaOffset[index] = t.baseTheta[index] - base
		}
	}
	return t
}

func (t *terrainGeometry) hydrostatic(spec caseSpec, weights hydrostaticWeights, theta, phi []float64) {
	// Exner weights scale by (p_e/p0)^κ. Integrate with the original
	// normalized weights after scaling θ′ by that factor. The horizontally
	// constant isothermal/reference offset is harmless and removed in output.
	for k := range spec.layers {
		first := k * spec.cells()
		for cell, scale := range t.exnerScale {
			index := first + cell
			anomaly := theta[index] - t.baseTheta[index]
			// This form reduces to theta bit for bit when scale is one.
			t.scaledTheta[index] = (theta[index] - t.thetaOffset[index]) + anomaly*(scale-1)
		}
	}
	weights.hydrostatic(spec, t.scaledTheta, phi)
}

func (t *terrainGeometry) slopeForce(theta []float64, from, to int) float64 {
	// ∂Φ|p = ∂Φ|σ + c_p θ ∂Π|σ. The analytic isothermal contribution has
	// already canceled; use only θ′ here, including across the cyclic seam.
	anomaly := 0.5 * ((theta[to] - t.baseTheta[to]) + (theta[from] - t.baseTheta[from]))
	return (airHeatCapacity * anomaly) * (t.exner[to] - t.exner[from])
}
