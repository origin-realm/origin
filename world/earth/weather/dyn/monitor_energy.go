// Copyright (c) 2018 MITgcm Developers and Contributors. See LICENSE.MITgcm.
// Adapted from MITgcm 7a34ab66: mon_ke.F, mon_vort3.F, and mon_surfcor.F.

package dyn

import (
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
)

func (c *caseHS94) monitorMechanicalEnergy(m *monitor) {
	var maxKE, weightedKE, volume, potential float64
	for base := 0; base < ny; base += tileRows {
		var tileKE, tileVol, tilePotential float64
		for k, thick := range layerThickness {
			for j := base; j < base+tileRows; j++ {
				geometry := c.grid.rows[j]
				row := k*cellCount + j*nx
				for i := 0; i < nx; i++ {
					index := row + i
					u, uEast, v := c.u[index], c.u[row+east(i, nx)], c.v[index]
					vNorth := 0.0
					if j+1 != ny {
						vNorth = c.v[index+nx]
					}
					west := ((u * u) * c.grid.dy) * geometry.dxCenter
					east := ((uEast * uEast) * c.grid.dy) * geometry.dxCenter
					south := ((v * v) * geometry.dxCorner) * c.grid.dy
					north := ((vNorth * vNorth) * c.grid.rows[j+1].dxCorner) * c.grid.dy
					ke := 0.25 * (float64(west) + float64(east) + float64(south) + float64(north))
					tileKE += float64(ke * thick)
					tileVol += float64(geometry.area * thick)
					maxKE = max(maxKE, ke*(1/geometry.area))
				}
			}
		}
		for j := base; j < base+tileRows; j++ {
			area := c.grid.rows[j].area
			for i := 0; i < nx; i++ {
				eta := c.eta[j*nx+i]
				tilePotential += float64(((0.5 * eta) * eta) * area)
			}
		}
		weightedKE += tileKE
		volume += tileVol
		potential += tilePotential
	}
	m.write("pe_b_mean", potential/volume)
	m.write("ke_max", maxKE)
	m.write("ke_mean", weightedKE/volume)
	m.write("ke_vol", volume)
}

func (c *caseHS94) monitorVorticity(m *monitor) {
	var low, high, sum, squares, volume float64
	for base := 0; base < ny; base += tileRows {
		var tileSum, tileSquares, tileVolume float64
		for k, thick := range layerThickness {
			// The two polar vorticity points have zero reciprocal area.
			for j := max(1, base); j < base+tileRows; j++ {
				geometry := c.grid.rows[j]
				weight := float64(geometry.faceArea * thick)
				row := k*cellCount + j*nx
				for i := 0; i < nx; i++ {
					index := row + i
					relative := (1 / geometry.faceArea) *
						(float64(c.v[index]*c.grid.dy) - float64(c.v[row+west(i, nx)]*c.grid.dy) -
							float64(c.u[index]*geometry.dxCenter) + float64(c.u[index-nx]*c.grid.rows[j-1].dxCenter))
					low, high = min(low, relative), max(high, relative)
					absolute := float64(relative) + geometry.coriolisSouth
					tileVolume += weight
					tileSum += float64(weight * absolute)
					tileSquares += float64((weight * absolute) * absolute)
				}
			}
		}
		sum += tileSum
		squares += tileSquares
		volume += tileVolume
	}
	mean := sum / volume
	sd := math.Sqrt(squares/volume - float64(mean*mean))
	m.write("vort_r_min", low)
	m.write("vort_r_max", high)
	m.write("vort_a_mean", mean)
	m.write("vort_a_sd", sd)
	// Vorticity thickness fraction is one on every nonzero area.
	m.write("vort_p_mean", mean)
	m.write("vort_p_sd", sd)
}

func (c *caseHS94) monitorThermalEnergy(m *monitor) {
	var area, thetaFlow, heatFlow, conversion float64
	ps := 0.5 * (pressureFaces[0] + pressureFaces[1])
	exner := nearest.Pow(ps/standardPressure, kappa)
	for base := 0; base < ny; base += tileRows {
		var tileArea, tileTheta, tileHeat, tileConversion float64
		for j := base; j < base+tileRows; j++ {
			cellArea := c.grid.rows[j].area
			for i := 0; i < nx; i++ {
				index := j*nx + i
				flux := (cellArea * c.w[index]) * c.theta[index]
				tileArea += cellArea
				tileTheta += float64(flux)
				tileHeat += float64((flux * airHeatCapacity) * exner)
			}
		}
		for k := 1; k < nz; k++ {
			ddPI := c.weights.lower[k] * 2
			for j := base; j < base+tileRows; j++ {
				coefficient := ddPI * c.grid.rows[j].area
				row := k*cellCount + j*nx
				for i := 0; i < nx; i++ {
					index := row + i
					tileConversion -= float64(((coefficient * c.w[index]) * (c.theta[index] + c.theta[index-cellCount])) * 0.5)
				}
			}
		}
		area += tileArea
		thetaFlow += tileTheta
		heatFlow += tileHeat
		conversion += tileConversion
	}
	m.write("surfExpan_theta_mean", thetaFlow/area)
	m.write("surfExpan_salt_mean", 0)
	m.write("surfExpan_Heat_mean", (heatFlow/area)*(1.0/9.81))
	m.write("En_Budget_T2PE_mean", (conversion/area)*(1.0/9.81))
}
