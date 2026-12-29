// Copyright (c) 2018 MITgcm Developers and Contributors. See ../../LICENSE.MITgcm.

package pressure

import "math"

type terrainStencil struct {
	west, south, center float64
}

// UseTerrain fits the existing linear free-surface solve to cell-wise dry
// reference depths. xRatio and yRatio apply to old Pa thickness on shared
// west/south faces. surfaceVolume (m³/kg) maps eta (Pa) to geopotential.
// The caller keeps the surfaceVolume slice unchanged for the life of s.
func (s *Solver) UseTerrain(layers, area, dxCenter, dxCorner []float64, dy float64, xRatio, yRatio, surfaceVolume []float64) {
	s.surfaceVolume = surfaceVolume
	s.terrain = make([]terrainStencil, s.nx*(s.ny+1))
	s.terrainPC = make([]terrainStencil, len(s.terrain))
	largest := 0.0
	for j := 0; j < s.ny; j++ {
		for i := 0; i < s.nx; i++ {
			cell := j*s.nx + i
			stencil := &s.terrain[cell]
			for _, thickness := range layers {
				stencil.west += float64(((dy * thickness) * xRatio[cell]) * (1 / dxCenter[j]))
				if j > 0 {
					stencil.south += float64(((dxCorner[j] * thickness) * yRatio[cell]) * (1 / dy))
				}
			}
			largest = max(largest, stencil.west, stencil.south)
		}
	}
	norm := 1 / largest
	globalArea := 0.0
	for first := 0; first < s.ny; first += s.tileRows {
		tileArea := 0.0
		for j := first; j < min(first+s.tileRows, s.ny); j++ {
			for i := 0; i < s.nx; i++ {
				tileArea += area[j]
			}
		}
		globalArea += tileArea
	}
	tolerance := (((norm * targetResidualW) / s.dt) * globalArea) / math.Sqrt(float64(s.nx*s.ny))
	s.norm, s.toleranceSquared = norm, tolerance*tolerance
	for cell := range s.terrain {
		s.terrain[cell].west *= norm
		s.terrain[cell].south *= norm
	}
	for j := 0; j < s.ny; j++ {
		for i := 0; i < s.nx; i++ {
			cell := j*s.nx + i
			op := &s.terrain[cell]
			east := j*s.nx + s.east[i]
			surface := (((norm * (1 / surfaceVolume[cell])) * area[j]) / s.dt) / s.dt
			op.center = -(op.west + s.terrain[east].west + op.south + s.terrain[cell+s.nx].south + surface)
		}
	}
	for j := 0; j < s.ny; j++ {
		for i := 0; i < s.nx; i++ {
			cell := j*s.nx + i
			op := s.terrain[cell]
			pc := &s.terrainPC[cell]
			westScale := precondOffDiag * (s.terrain[j*s.nx+s.west[i]].center + op.center)
			pc.west, pc.center = -op.west/(westScale*westScale), 1/op.center
			if j > 0 {
				southScale := precondOffDiag * (s.terrain[cell-s.nx].center + op.center)
				pc.south = -op.south / (southScale * southScale)
			}
		}
	}
}

// SolveTerrain stores implicit surface geopotential in geo, not pressure.
func (s *Solver) SolveTerrain(eta, transportX, transportY, geo []float64) bool {
	_, _, converged := s.solve(eta, eta, transportX, transportY, geo)
	return converged
}

func (s *Solver) applyTerrain(dst, x []float64, coefficients []terrainStencil) {
	for j := 0; j < s.ny; j++ {
		start := j * s.nx
		south, north := max(j-1, 0)*s.nx, min(j+1, s.ny-1)*s.nx
		for i := 0; i < s.nx; i++ {
			cell := start + i
			west, east := start+s.west[i], start+s.east[i]
			op := coefficients[cell]
			dst[cell] = float64(op.west*x[west]) + float64(coefficients[east].west*x[east]) +
				float64(op.south*x[south+i]) + float64(coefficients[cell+s.nx].south*x[north+i]) +
				float64(op.center*x[cell])
		}
	}
}
