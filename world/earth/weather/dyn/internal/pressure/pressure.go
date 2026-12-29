// Copyright (c) 2018 MITgcm Developers and Contributors. See ../../LICENSE.MITgcm.
// Adapted from MITgcm 7a34ab66: solve_for_pressure.F, calc_div_ghat.F,
// ini_cg2d.F, and cg2d.F (linear free surface in hs94.128x64x5).

package pressure

import "math"

const (
	targetResidualW = 9e-16
	precondOffDiag  = 0.51
	maxIterations   = 200
)

type rowOperator struct {
	aWest, aSouth, aCenter float64
	pWest, pSouth, pCenter float64
	surface                float64
}

// Solver holds the fixed pressure operator and the work arrays for one grid.
// The same solver cannot be used by concurrent calls to SolveLayers.
type Solver struct {
	nx, ny, tileRows, levels int
	dt, buoyancy, recipBo    float64
	norm, toleranceSquared   float64
	rows                     []rowOperator
	west, east               []int
	rhs, residual            []float64
	direction, work          []float64
	terrain, terrainPC       []terrainStencil
	surfaceVolume            []float64
}

// New builds the HS94 pressure operator on a full, uniform-depth spherical
// grid with periodic longitude and closed poles. layers lists the thicknesses
// in model level order, and the metric slices list values by latitude row.
func New(nx, ny, tileRows int, dt float64, layers []float64, buoyancy, dy float64, area, dxCenter, dxCorner []float64) *Solver {
	if nx <= 0 || ny <= 0 || tileRows <= 0 || len(layers) == 0 {
		panic("pressure: invalid grid dimensions")
	}
	n := nx * ny
	s := &Solver{
		nx: nx, ny: ny, tileRows: tileRows, levels: len(layers),
		dt: dt, buoyancy: buoyancy, recipBo: 1 / buoyancy,
		rows: make([]rowOperator, ny+1), west: make([]int, nx), east: make([]int, nx),
		rhs: make([]float64, n), residual: make([]float64, n),
		direction: make([]float64, n), work: make([]float64, n),
	}
	for i := range s.west {
		s.west[i] = (i + nx - 1) % nx
		s.east[i] = (i + 1) % nx
	}

	// INI_CG2D integrates each face before obtaining the global normalizer.
	var largest float64
	recipDY := 1 / dy
	for j := 0; j < ny; j++ {
		row := &s.rows[j]
		recipDX := 1 / dxCenter[j]
		for _, thickness := range layers {
			row.aWest += float64((dy * thickness) * recipDX)
			if j != 0 {
				row.aSouth += float64((dxCorner[j] * thickness) * recipDY)
			}
		}
		largest = max(largest, math.Abs(row.aWest), math.Abs(row.aSouth))
	}
	s.norm = 1
	if largest != 0 {
		s.norm = 1 / largest
	}
	for j := 0; j < ny; j++ {
		s.rows[j].aWest *= s.norm
		s.rows[j].aSouth *= s.norm
	}
	for j := 0; j < ny; j++ {
		row := &s.rows[j]
		row.surface = (area[j] / dt) / dt
		surfaceDiagonal := (((s.norm * s.recipBo) * area[j]) / dt) / dt
		row.aCenter = -(row.aWest + row.aWest + row.aSouth + s.rows[j+1].aSouth + surfaceDiagonal)
	}
	for j := 0; j < ny; j++ {
		row := &s.rows[j]
		row.pCenter = 1 / row.aCenter
		westScale := precondOffDiag * (row.aCenter + row.aCenter)
		row.pWest = -row.aWest / (westScale * westScale)
		if j != 0 {
			southScale := precondOffDiag * (s.rows[j-1].aCenter + row.aCenter)
			row.pSouth = -row.aSouth / (southScale * southScale)
		}
	}

	// INI_GLOBAL_DOMAIN accumulates the area cell by cell within each tile.
	var globalArea float64
	for first := 0; first < ny; first += tileRows {
		var tileArea float64
		for j := first; j < min(first+tileRows, ny); j++ {
			for i := 0; i < nx; i++ {
				tileArea += area[j]
			}
		}
		globalArea += tileArea
	}
	tolerance := (((s.norm * targetResidualW) / dt) * globalArea) / math.Sqrt(float64(n))
	s.toleranceSquared = tolerance * tolerance
	return s
}

// SolveLayers writes the uncorrected new surface pressure to next. The initial
// pressure guess is etaN, and etaH is the previous conserved surface pressure.
// Fields are longitude-fast; the transports are stacked by level in the same
// order as layers, giving the provisional west/south flux (face length times
// layer thickness times velocity) before the pressure correction and before
// division by dt. The solver returns CG2D's initial residual and iteration count.
func (s *Solver) SolveLayers(etaN, etaH, transportX, transportY, next []float64) (initialResidual float64, iterations int) {
	initialResidual, iterations, _ = s.solve(etaN, etaH, transportX, transportY, next)
	return initialResidual, iterations
}

func (s *Solver) solve(etaN, etaH, transportX, transportY, next []float64) (initialResidual float64, iterations int, converged bool) {
	s.prepareRHS(etaH, transportX, transportY)
	if s.surfaceVolume == nil {
		for i := range s.rhs {
			next[i] = s.buoyancy * etaN[i]
		}
	} else {
		for i, volume := range s.surfaceVolume {
			next[i] = volume * etaN[i]
		}
	}
	s.applyOperator(s.work, next)
	for i := range s.residual {
		s.residual[i] = s.rhs[i] - s.work[i]
	}
	clear(s.direction)
	residualSquared := s.dot(s.residual, s.residual)
	initialResidual = math.Sqrt(residualSquared)
	previousDot := 1.0
	for iterations < maxIterations && !(residualSquared < s.toleranceSquared) {
		s.applyPreconditioner(s.work, s.residual)
		preconditionedDot := s.dot(s.work, s.residual)
		beta := preconditionedDot / previousDot
		previousDot = preconditionedDot
		for i := range s.direction {
			s.direction[i] = s.work[i] + float64(beta*s.direction[i])
		}

		s.applyOperator(s.work, s.direction)
		alpha := preconditionedDot / s.dot(s.direction, s.work)
		for i := range s.residual {
			next[i] += float64(alpha * s.direction[i])
			s.residual[i] -= float64(alpha * s.work[i])
		}
		iterations++
		residualSquared = s.dot(s.residual, s.residual)
	}
	if s.surfaceVolume == nil {
		for i := range s.rhs {
			next[i] *= s.recipBo
		}
	}
	return initialResidual, iterations, residualSquared < s.toleranceSquared
}

func (s *Solver) prepareRHS(etaH, transportX, transportY []float64) {
	clear(s.rhs)
	// CALC_DIV_GHAT adds the two directional divergences separately, from
	// the last level to the first. Integrating the fluxes first changes rounding.
	for k := s.levels - 1; k >= 0; k-- {
		level := k * len(s.rhs)
		for j := 0; j < s.ny; j++ {
			start := j * s.nx
			face := level + start
			for i := 0; i < s.nx; i++ {
				west := transportX[face+i] / s.dt
				east := transportX[face+s.east[i]] / s.dt
				var south, north float64
				if j != 0 {
					south = transportY[face+i] / s.dt
				}
				if j != s.ny-1 {
					north = transportY[face+s.nx+i] / s.dt
				}
				cell := start + i
				s.rhs[cell] = ((s.rhs[cell] + east) - west + north) - south
			}
		}
	}
	for j := 0; j < s.ny; j++ {
		start := j * s.nx
		for i := start; i < start+s.nx; i++ {
			s.rhs[i] = (s.rhs[i] - float64(s.rows[j].surface*etaH[i])) * s.norm
		}
	}
}

// Centers outside the latitude range are clamped; their stencil coefficients
// vanish at the poles. Tile edges inside that range use the adjacent row.
// The multiplication conversions keep Go from contracting any sum with an FMA.
func (s *Solver) applyOperator(dst, x []float64) {
	if s.terrain != nil {
		s.applyTerrain(dst, x, s.terrain)
		return
	}
	for j := 0; j < s.ny; j++ {
		start := j * s.nx
		south := max(j-1, 0) * s.nx
		north := min(j+1, s.ny-1) * s.nx
		row, northRow := s.rows[j], s.rows[j+1]
		for i := 0; i < s.nx; i++ {
			cell := start + i
			dst[cell] = float64(row.aWest*x[start+s.west[i]]) +
				float64(row.aWest*x[start+s.east[i]]) +
				float64(row.aSouth*x[south+i]) +
				float64(northRow.aSouth*x[north+i]) +
				float64(row.aCenter*x[cell])
		}
	}
}

func (s *Solver) applyPreconditioner(dst, x []float64) {
	if s.terrainPC != nil {
		s.applyTerrain(dst, x, s.terrainPC)
		return
	}
	for j := 0; j < s.ny; j++ {
		start := j * s.nx
		south := max(j-1, 0) * s.nx
		north := min(j+1, s.ny-1) * s.nx
		row, northRow := s.rows[j], s.rows[j+1]
		for i := 0; i < s.nx; i++ {
			cell := start + i
			dst[cell] = float64(row.pCenter*x[cell]) +
				float64(row.pWest*x[start+s.west[i]]) +
				float64(row.pWest*x[start+s.east[i]]) +
				float64(row.pSouth*x[south+i]) +
				float64(northRow.pSouth*x[north+i])
		}
	}
}

func (s *Solver) dot(x, y []float64) float64 {
	var sum float64
	for first := 0; first < s.ny; first += s.tileRows {
		var tileSum float64
		for i, end := first*s.nx, min(first+s.tileRows, s.ny)*s.nx; i < end; i++ {
			tileSum += float64(x[i] * y[i])
		}
		sum += tileSum
	}
	return sum
}
