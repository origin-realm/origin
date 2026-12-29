// Copyright (c) 2018 MITgcm Developers and Contributors. See LICENSE.MITgcm.
// Adapted from MITgcm 7a34ab66: HS94 external_forcing.F and the centered
// GAD tracer branch of temp_integrate.F, calc_adv_flow.F and gad_calc_rhs.F.

package dyn

import "github.com/origin-realm/origin/seshat/nearest"

type thermal struct {
	intended, relax   []float64
	previous, next    []float64
	zonal, meridional []float64
	vertical, vFlux   []float64
}

func newThermal(grid *mesh) thermal {
	spec := grid.spec
	ny, nz, cells := spec.ny, spec.levels(), spec.cells()
	fields := cells * nz
	t := thermal{
		intended: make([]float64, nz*ny), relax: make([]float64, nz*ny),
		previous: make([]float64, fields), next: make([]float64, fields),
		zonal: make([]float64, fields), meridional: make([]float64, fields),
		vertical: make([]float64, fields+cells), vFlux: make([]float64, fields+cells),
	}
	for k := range spec.layers {
		p := 0.5 * (spec.faces[k] + spec.faces[k+1])
		limit := 200 / nearest.Pow(p/standardPressure, kappa)
		latitudeFactor := 10 * nearest.Log(p/standardPressure)
		ka, ks := 1.0/(40.0*86400), 1.0/(4.0*86400)
		for j := 0; j < ny; j++ {
			sine, cosine := nearest.Sincos(grid.rows[j].center * degrees)
			cosSquared := cosine * cosine
			term1 := 60 * (sine * sine)
			term2 := latitudeFactor * cosSquared
			t.intended[k*ny+j] = max(limit, (315-float64(term1))-float64(term2))
			weight := max(0, (float64(p*(1.0/standardPressure))-0.7)/(1.0-0.7))
			t.relax[k*ny+j] = ka + float64(((ks-ka)*weight)*(cosSquared*cosSquared))
		}
	}
	return t
}

func (t *thermal) step(grid *mesh, theta, w, x, y []float64, iteration int, unforced bool) {
	spec := grid.spec
	nx, ny, cellCount := spec.nx, spec.ny, spec.cells()
	for k := range spec.layers {
		for j := 0; j < ny; j++ {
			row := k*cellCount + j*nx
			for i := 0; i < nx; i++ {
				index := row + i
				t.zonal[index] = x[index] * (theta[index] + theta[row+west(i, nx)]) * 0.5
				if j != 0 {
					t.meridional[index] = y[index] * (theta[index] + theta[index-nx]) * 0.5
				}
				if k != 0 {
					t.vertical[index] = w[index] * grid.rows[j].area
					t.vFlux[index] = t.vertical[index] * (theta[index] + theta[index-cellCount]) * 0.5
				}
			}
		}
	}
	ab := 0.0
	if iteration > 0 {
		ab = 0.5 + 0.1
	}
	for k, thickness := range spec.layers {
		for j := 0; j < ny; j++ {
			row := k*cellCount + j*nx
			weight := (-(1 / thickness)) * (1 / grid.rows[j].area)
			for i := 0; i < nx; i++ {
				index := row + i
				right := row + east(i, nx)
				face, north, northFlux := index+cellCount, 0.0, 0.0
				if j+1 != ny {
					north, northFlux = y[index+nx], t.meridional[index+nx]
				}
				divergence := (x[right] - x[index]) + (north - y[index]) - (t.vertical[face] - t.vertical[index])
				fluxDivergence := (t.zonal[right] - t.zonal[index]) + (northFlux - t.meridional[index]) - (t.vFlux[face] - t.vFlux[index])
				advection := weight * (fluxDivergence - float64(theta[index]*divergence))
				if terrain := grid.terrain; terrain != nil {
					advection /= terrain.ratio[j*nx+i]
				}
				forcing := -t.relax[k*ny+j] * (theta[index] - t.intended[k*ny+j])
				if unforced {
					forcing = 0
				}
				tendency := float64(advection) + float64(forcing)
				t.next[index] = theta[index] + float64(spec.dt*(tendency+float64(ab*(tendency-t.previous[index]))))
				t.previous[index] = tendency
			}
		}
	}
	copy(theta, t.next[:])
}
