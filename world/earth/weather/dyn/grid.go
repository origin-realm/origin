// Copyright (c) 2018 MITgcm Developers and Contributors. See LICENSE.MITgcm.
// Adapted from MITgcm 7a34ab66: ini_spherical_polar_grid.F and ini_cori.F.

package dyn

import (
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
)

const (
	nx          = 128
	ny          = 64
	nz          = 5
	tileRows    = 32
	cellCount   = nx * ny
	fieldCount  = cellCount * nz
	timeStep    = 450
	radius      = 6370e3
	degrees     = float64(math.Pi) / 180
	angularStep = 2.8125
	omega       = float64(2*math.Pi) / 86164
)

type latitudeRow struct {
	center, south                              float64
	dxCenter, dxCorner                         float64
	area, faceArea                             float64
	coriolisCenter, coriolisSouth, coriolisCos float64
	tanCenter, tanSouth                        float64
}

type mesh struct {
	spec caseSpec
	// Include the north face separately. Both polar faces are closed.
	rows []latitudeRow
	dy   float64
	// Set only for the terrain short case; HS94 retains its original geometry.
	terrain *terrainGeometry
}

type caseSpec struct {
	nx, ny, tileRows int
	dt               float64
	layers, faces    []float64
	refTheta         []float64
}

func (s caseSpec) cells() int  { return s.nx * s.ny }
func (s caseSpec) levels() int { return len(s.layers) }

func shortSpec() caseSpec {
	return caseSpec{nx, ny, tileRows, timeStep, layerThickness[:], pressureFaces[:], refTheta[:]}
}

func climateSpec() caseSpec {
	return caseSpec{72, 36, 18, 900,
		[]float64{5000, 10000, 15000, 15000, 15000, 15000, 15000, 10000},
		[]float64{100000, 95000, 85000, 70000, 55000, 40000, 25000, 10000, 0},
		[]float64{284, 289, 296, 305, 316, 331, 360, 450},
	}
}

func terrainSpec(deg, seconds float64) caseSpec {
	spec := climateSpec()
	spec.nx, spec.ny = int(360/deg), int(180/deg)
	spec.tileRows, spec.dt = spec.ny/2, seconds
	return spec
}

func newMesh(spec caseSpec) mesh {
	grid := mesh{spec: spec, rows: make([]latitudeRow, spec.ny+1)}
	latitudeStep, longitudeStep := 180.0/float64(spec.ny), 360.0/float64(spec.nx)
	grid.dy = float64(radius*latitudeStep) * degrees
	areaFactor := float64(radius*radius*longitudeStep) * degrees
	for j := range grid.rows {
		south := -90.0 + float64(float64(j)*latitudeStep)
		center := south + float64(latitudeStep*0.5)
		sinCenter, cosCenter := nearest.Sincos(center * degrees)
		sinSouth, cosSouth := nearest.Sincos(south * degrees)
		dxCenter := ((radius * cosCenter) * longitudeStep) * degrees
		dxCorner := ((radius * cosSouth) * longitudeStep) * degrees
		if dxCorner < 1 {
			dxCorner = 0
		}
		var area, faceArea float64
		if j != spec.ny {
			area = areaFactor * math.Abs(nearest.Sin((south+latitudeStep)*degrees)-sinSouth)
		}
		if j != 0 && j != spec.ny {
			faceArea = areaFactor * math.Abs(sinCenter-nearest.Sin((center-latitudeStep)*degrees))
		}
		grid.rows[j] = latitudeRow{
			center: center, south: south, dxCenter: dxCenter, dxCorner: dxCorner,
			area: area, faceArea: faceArea, coriolisCenter: (2 * omega) * sinCenter,
			coriolisSouth: (2 * omega) * sinSouth, coriolisCos: (2 * omega) * cosCenter,
			tanCenter: sinCenter / cosCenter, tanSouth: sinSouth / cosSouth,
		}
	}
	return grid
}

func west(i, columns int) int {
	if i == 0 {
		return columns - 1
	}
	return i - 1
}

func east(i, columns int) int {
	if i+1 == columns {
		return 0
	}
	return i + 1
}
