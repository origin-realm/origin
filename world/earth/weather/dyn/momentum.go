// Copyright (c) 2018 MITgcm Developers and Contributors. See LICENSE.MITgcm.
// Adapted from MITgcm 7a34ab66: HS94 mom_fluxform, timestep, and external_forcing.

package dyn

var layerThickness = [nz]float64{10000, 25000, 30000, 20000, 15000}

type momentum struct {
	gu, gv, previousU, previousV []float64
	transportX, transportY       []float64
	uZonal, uMeridional          []float64
	vZonal, vMeridional          []float64
	uVertical, vVertical         []float64
}

func newMomentum(spec caseSpec) momentum {
	cells := spec.cells()
	fields := cells * spec.levels()
	return momentum{
		gu: make([]float64, fields), gv: make([]float64, fields),
		previousU: make([]float64, fields), previousV: make([]float64, fields),
		transportX: make([]float64, fields), transportY: make([]float64, fields),
		uZonal: make([]float64, cells), uMeridional: make([]float64, cells),
		vZonal: make([]float64, cells), vMeridional: make([]float64, cells),
		uVertical: make([]float64, fields+cells), vVertical: make([]float64, fields+cells),
	}
}

func (m *momentum) predict(grid *mesh, u, v, w, phi, theta []float64, iteration int) {
	spec := grid.spec
	nx, ny, cellCount := spec.nx, spec.ny, spec.cells()
	grid.horizontalTransports(u, v, m.transportX[:], m.transportY[:], false)
	m.verticalFluxes(grid, u, v, w)
	ab := 0.0
	if iteration > 0 {
		ab = 0.5 + 0.1
	}
	for k, thickness := range spec.layers {
		level := k * cellCount
		m.horizontalFluxes(spec, u[level:level+cellCount], v[level:level+cellCount],
			m.transportX[level:level+cellCount], m.transportY[level:level+cellCount])
		pressureRatio := float64(0.5 * (float64(spec.faces[k]*(1.0/standardPressure)) + float64(spec.faces[k+1]*(1.0/standardPressure))))
		drag := (1.0 / 86400) * max(0, (pressureRatio-0.7)/(1.0-0.7))
		for j := 0; j < ny; j++ {
			row := j * nx
			geometry := grid.rows[j]
			weightU := (-(1 / thickness)) * (1 / geometry.area)
			for i := 0; i < nx; i++ {
				cell := row + i
				index := level + cell
				left, right := row+west(i, nx), row+east(i, nx)
				vNorth, vNorthLeft, northFlux := 0.0, 0.0, 0.0
				if j+1 != ny {
					vNorth, vNorthLeft = v[index+nx], v[level+left+nx]
					northFlux = m.uMeridional[cell+nx]
				}
				du := float64(weightU * ((m.uZonal[cell] - m.uZonal[left]) + (northFlux - m.uMeridional[cell]) -
					(m.uVertical[index+cellCount] - m.uVertical[index])))
				phiX := phi[index] - phi[level+left]
				if t := grid.terrain; t != nil {
					du /= t.xRatio[cell]
					phiX += t.slopeForce(theta, level+left, index)
				}
				metricU := (((u[index] * (1.0 / radius)) * 0.25) *
					(v[index] + v[level+left] + vNorth + vNorthLeft)) * geometry.tanCenter
				coriolisU := 0.5 * (float64((geometry.coriolisCenter*0.5)*(v[index]+vNorth)) +
					float64((geometry.coriolisCenter*0.5)*(v[level+left]+vNorthLeft)))
				du = ((du + float64(metricU)) + float64(coriolisU)) - float64(drag*u[index])
				gradX := (1 / geometry.dxCenter) * phiX
				m.gu[index] = u[index] + float64(spec.dt*(du+float64(ab*(du-m.previousU[index]))-float64(gradX)))
				m.previousU[index] = du
				if j == 0 {
					m.gv[index] = 0
					continue
				}
				weightV := (-(1 / thickness)) * (1 / geometry.faceArea)
				dv := float64(weightV * ((m.vZonal[right] - m.vZonal[cell]) + (m.vMeridional[cell] - m.vMeridional[cell-nx]) -
					(m.vVertical[index+cellCount] - m.vVertical[index])))
				phiY := phi[index] - phi[index-nx]
				if t := grid.terrain; t != nil {
					dv /= t.yRatio[cell]
					phiY += t.slopeForce(theta, index-nx, index)
				}
				uFour := u[index] + u[level+right] + u[index-nx] + u[level+right-nx]
				metricV := ((((-1.0 / radius) * 0.25) * uFour) * 0.25 * uFour) * geometry.tanSouth
				coriolisV := -0.5 * (float64((geometry.coriolisCenter*0.5)*(u[index]+u[level+right])) +
					float64((grid.rows[j-1].coriolisCenter*0.5)*(u[index-nx]+u[level+right-nx])))
				dv = ((dv + float64(metricV)) + float64(coriolisV)) - float64(drag*v[index])
				gradY := (1 / grid.dy) * phiY
				m.gv[index] = v[index] + float64(spec.dt*(dv+float64(ab*(dv-m.previousV[index]))-float64(gradY)))
				m.previousV[index] = dv
			}
		}
	}
	grid.horizontalTransports(m.gu[:], m.gv[:], m.transportX[:], m.transportY[:], false)
}

func (m *momentum) horizontalFluxes(spec caseSpec, u, v, transportX, transportY []float64) {
	nx, ny := spec.nx, spec.ny
	for j := 0; j < ny; j++ {
		row := j * nx
		for i := 0; i < nx; i++ {
			cell := row + i
			left, right := row+west(i, nx), row+east(i, nx)
			m.uZonal[cell] = (0.25 * (transportX[cell] + transportX[right])) * (u[cell] + u[right])
			if j == 0 {
				m.uMeridional[cell], m.vZonal[cell] = 0, 0
			} else {
				m.uMeridional[cell] = (0.25 * (transportY[cell] + transportY[left])) * (u[cell] + u[cell-nx])
				m.vZonal[cell] = (0.25 * (transportX[cell] + transportX[cell-nx])) * (v[cell] + v[left])
			}
			if j+1 == ny {
				m.vMeridional[cell] = (0.25 * transportY[cell]) * v[cell]
			} else {
				m.vMeridional[cell] = (0.25 * (transportY[cell] + transportY[cell+nx])) * (v[cell] + v[cell+nx])
			}
		}
	}
}

func (m *momentum) verticalFluxes(grid *mesh, u, v, w []float64) {
	nx, ny, cellCount := grid.spec.nx, grid.spec.ny, grid.spec.cells()
	for k := range grid.spec.layers {
		for j := 0; j < ny; j++ {
			row := k*cellCount + j*nx
			area := grid.rows[j].area
			for i := 0; i < nx; i++ {
				index := row + i
				self := float64(w[index] * area)
				up := 0.5 * (float64(w[row+west(i, nx)]*area) + self)
				targetU := u[index]
				if k != 0 {
					targetU = 0.5 * (u[index] + u[index-cellCount])
				}
				m.uVertical[index] = up * targetU
				if j != 0 {
					vp := 0.5 * (float64(w[index-nx]*grid.rows[j-1].area) + self)
					targetV := v[index]
					if k != 0 {
						targetV = 0.5 * (v[index] + v[index-cellCount])
					}
					m.vVertical[index] = vp * targetV
				}
			}
		}
	}
}

func (grid *mesh) horizontalTransports(u, v, x, y []float64, velocityFirst bool) {
	nx, ny, cellCount := grid.spec.nx, grid.spec.ny, grid.spec.cells()
	for k, thickness := range grid.spec.layers {
		for j := 0; j < ny; j++ {
			first := k*cellCount + j*nx
			dx := grid.rows[j].dxCorner
			for index := first; index < first+nx; index++ {
				if velocityFirst {
					x[index], y[index] = (u[index]*grid.dy)*thickness, (v[index]*dx)*thickness
				} else {
					x[index], y[index] = (grid.dy*thickness)*u[index], (dx*thickness)*v[index]
				}
			}
		}
	}
	if t := grid.terrain; t != nil {
		for k := range grid.spec.layers {
			for cell := range t.xRatio {
				index := k*cellCount + cell
				x[index] *= t.xRatio[cell]
				y[index] *= t.yRatio[cell]
			}
		}
	}
}

func (m *momentum) correct(grid *mesh, u, v, surfacePressure []float64) {
	spec := grid.spec
	nx, ny, cellCount := spec.nx, spec.ny, spec.cells()
	fieldCount := len(u)
	for j := 0; j < ny; j++ {
		row := j * nx
		invDX := 1 / grid.rows[j].dxCenter
		invDY := 1 / grid.dy
		for i := 0; i < nx; i++ {
			cell := row + i
			deltaU := -spec.dt * (invDX * (surfacePressure[cell] - surfacePressure[row+west(i, nx)]))
			deltaV := 0.0
			if j != 0 {
				deltaV = -spec.dt * (invDY * (surfacePressure[cell] - surfacePressure[cell-nx]))
			}
			for index := cell; index < fieldCount; index += cellCount {
				u[index] = m.gu[index] + float64(deltaU)
				v[index] = m.gv[index] + float64(deltaV)
			}
		}
	}
}

// continuity is the full-cell p-coordinate branch of MITgcm integrate_for_w.F.
func (grid *mesh) continuity(eta, w, x, y []float64) {
	spec := grid.spec
	nx, ny, cellCount := spec.nx, spec.ny, spec.cells()
	nz := spec.levels()
	divergence := make([]float64, nz)
	for j := 0; j < ny; j++ {
		row := j * nx
		invArea := 1 / grid.rows[j].area
		for i := 0; i < nx; i++ {
			cell := row + i
			barotropic := 0.0
			for k := 0; k < nz; k++ {
				index := k*cellCount + cell
				north := 0.0
				if j+1 != ny {
					north = y[index+nx]
				}
				divergence[k] = ((x[k*cellCount+row+east(i, nx)] - x[index]) + north) - y[index]
				barotropic += divergence[k]
			}
			eta[cell] += float64(spec.dt * float64(-barotropic*invArea))
			nextFace := 0.0
			for k := nz - 1; k >= 0; k-- {
				nextFace += float64(-divergence[k] * invArea)
				w[k*cellCount+cell] = nextFace
			}
		}
	}
}
