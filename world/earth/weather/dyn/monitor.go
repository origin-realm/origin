// Copyright (c) 2018 MITgcm Developers and Contributors. See LICENSE.MITgcm.
// Adapted from MITgcm 7a34ab66: mon_stats_rs.F.

package dyn

import (
	"fmt"
	"io"
	"math"
)

type monitor struct {
	out io.Writer
	err error
}

func (m *monitor) write(name string, value float64) {
	if m.err == nil {
		_, m.err = fmt.Fprintf(m.out, "%%MON %-28s = %.13E\n", name, value)
	}
}

func (grid mesh) monitorGrid(mon *monitor) {
	longitudes := func(i, _ int) float64 { return float64(i) * angularStep }
	latitudes := func(_, j int) float64 { return grid.rows[j].center }
	centerLength := func(_, j int) float64 { return grid.rows[j].dxCenter }
	edgeLength := func(_, j int) float64 { return grid.rows[j].dxCorner }
	meridionalLength := func(_, _ int) float64 { return grid.dy }
	cellArea := func(_, j int) float64 { return grid.rows[j].area }
	edgeArea := func(_, j int) float64 { return grid.rows[j].faceArea }
	for _, field := range []struct {
		name string
		get  func(i, j int) float64
	}{
		{"XC", func(i, j int) float64 { return float64(longitudes(i, j)) + 0.5*angularStep }},
		{"XG", longitudes}, {"DXC", centerLength}, {"DXF", centerLength},
		{"DXG", edgeLength}, {"DXV", edgeLength},
		{"YC", latitudes}, {"YG", func(_, j int) float64 { return grid.rows[j].south }},
		{"DYC", meridionalLength}, {"DYF", meridionalLength},
		{"DYG", meridionalLength}, {"DYU", meridionalLength},
		{"RA", cellArea}, {"RAW", cellArea}, {"RAS", edgeArea}, {"RAZ", edgeArea},
		{"AngleCS", func(_, _ int) float64 { return 1 }},
		{"AngleSN", func(_, _ int) float64 { return 0 }},
		{"fCori", func(_, j int) float64 { return grid.rows[j].coriolisCenter }},
		{"fCoriG", func(_, j int) float64 { return grid.rows[j].coriolisSouth }},
		{"fCoriCos", func(_, j int) float64 { return grid.rows[j].coriolisCos }},
	} {
		lo, hi, mean, sd := gridStatistics(field.get)
		mon.write(field.name+"_max", hi)
		mon.write(field.name+"_min", lo)
		mon.write(field.name+"_mean", mean)
		mon.write(field.name+"_sd", sd)
	}
}

func gridStatistics(at func(i, j int) float64) (lo, hi, mean, sd float64) {
	lo, hi = at(0, 0), at(0, 0)
	for base := 0; base < ny; base += tileRows {
		tileSum := 0.0
		for j := base; j < base+tileRows; j++ {
			for i := 0; i < nx; i++ {
				value := at(i, j)
				lo, hi = min(lo, value), max(hi, value)
				tileSum += value
			}
		}
		mean += tileSum
	}
	mean = float64(mean * (1.0 / cellCount))
	for base := 0; base < ny; base += tileRows {
		tileSquare := 0.0
		for j := base; j < base+tileRows; j++ {
			for i := 0; i < nx; i++ {
				difference := at(i, j) - mean
				tileSquare += float64(difference * difference)
			}
		}
		sd += tileSquare
	}
	return lo, hi, mean, math.Sqrt(sd * (1.0 / cellCount))
}

var interfaceThickness = [nz]float64{5000, 17500, 27500, 25000, 17500}

func (c *caseHS94) monitorState(m *monitor, step int) {
	m.write("time_tsnumber", float64(step))
	m.write("time_secondsf", float64(step*timeStep))
	c.grid.monitorField(m, "eta", c.eta[:], layerThickness[:1], false, false)
	c.grid.monitorField(m, "uvel", c.u[:], layerThickness[:], false, true)
	c.grid.monitorField(m, "vvel", c.v[:], layerThickness[:], true, false)
	c.grid.monitorField(m, "wvel", c.w[:], interfaceThickness[:], false, false)
	c.grid.monitorField(m, "theta", c.theta, layerThickness[:], false, false)
	// A dry, zero-initialized second tracer has neither a source nor a flux.
	for _, suffix := range []string{"max", "min", "mean", "sd", "del2"} {
		m.write("dynstat_salt_"+suffix, 0)
	}
	c.monitorCourant(m)
	c.monitorMechanicalEnergy(m)
	c.monitorVorticity(m)
	c.monitorThermalEnergy(m)
}

// monitorField follows MON_CALC_STATS_RL with full-depth cells and a closed
// meridional face at the poles. The polar stencil uses the field's own hFac
// halo: zonal velocity wraps but the tracer and meridional-face masks close.
func (grid *mesh) monitorField(m *monitor, name string, field, thickness []float64, meridionalFace, wrapLatitude bool) {
	lo, hi := math.Inf(1), math.Inf(-1)
	meanNumerator, volume, squareCurvature, points := 0.0, 0.0, 0.0, 0
	for base := 0; base < ny; base += tileRows {
		tileMean, tileVol, tileCurvature := 0.0, 0.0, 0.0
		for k, thick := range thickness {
			level := k * cellCount
			for j := base; j < base+tileRows; j++ {
				area := grid.rows[j].area
				if meridionalFace {
					area = grid.rows[j].faceArea
					if area == 0 {
						continue
					}
				}
				row := level + j*nx
				north, south := level+((j+1)%ny)*nx, level+((j+ny-1)%ny)*nx
				weight := float64(area * thick)
				for i := 0; i < nx; i++ {
					value := field[row+i]
					lo, hi = min(lo, value), max(hi, value)
					dx := (field[row+east(i, nx)] - value) + (field[row+west(i, nx)] - value)
					dy := 0.0
					firstWetRow := 0
					if meridionalFace {
						firstWetRow = 1
					}
					if wrapLatitude || (j > firstWetRow && j < ny-1) {
						dy = (field[north+i] - value) + (field[south+i] - value)
					}
					tileCurvature = (tileCurvature + float64(dx*dx)) + float64(dy*dy)
					tileVol += weight
					tileMean += float64(weight * value)
					points++
				}
			}
		}
		meanNumerator += tileMean
		volume += tileVol
		squareCurvature += tileCurvature
	}
	mean := meanNumerator / volume
	square := 0.0
	for base := 0; base < ny; base += tileRows {
		tileSquare := 0.0
		for k, thick := range thickness {
			for j := base; j < base+tileRows; j++ {
				area := grid.rows[j].area
				if meridionalFace {
					area = grid.rows[j].faceArea
				}
				weight := float64(area * thick)
				row := k*cellCount + j*nx
				for i := 0; i < nx; i++ {
					deviation := field[row+i] - mean
					tileSquare += float64((weight * deviation) * deviation)
				}
			}
		}
		square += tileSquare
	}
	prefix := "dynstat_" + name
	m.write(prefix+"_max", hi)
	m.write(prefix+"_min", lo)
	m.write(prefix+"_mean", mean)
	m.write(prefix+"_sd", math.Sqrt(square/volume))
	m.write(prefix+"_del2", math.Sqrt(squareCurvature)/float64(points))
}

func (c *caseHS94) monitorCourant(m *monitor) {
	var u, v, w, cellW float64
	for k := 0; k < nz; k++ {
		for j := 0; j < ny; j++ {
			row := k*cellCount + j*nx
			for i := 0; i < nx; i++ {
				index := row + i
				u = max(u, (math.Abs(c.u[index])*(1/c.grid.rows[j].dxCenter))*timeStep)
				v = max(v, (math.Abs(c.v[index])*(1/c.grid.dy))*timeStep)
				w = max(w, (math.Abs(c.w[index])*(1/interfaceThickness[k]))*timeStep)
				if k > 0 {
					cellW = max(cellW, (math.Abs(c.w[index])*timeStep)*max(1/layerThickness[k], 1/layerThickness[k-1]))
				}
			}
		}
	}
	m.write("advcfl_uvel_max", u)
	m.write("advcfl_vvel_max", v)
	m.write("advcfl_wvel_max", w)
	m.write("advcfl_W_hf_max", cellW)
}
