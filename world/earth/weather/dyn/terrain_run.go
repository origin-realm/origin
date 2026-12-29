package dyn

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

// TerrainShortOptions selects one diagnostic evolution, not the Earth chain.
type TerrainShortOptions struct {
	Case            string // old, zero, mountain, real
	GridDegrees     float64
	StepSeconds     int
	DurationSeconds int
}

// RunTerrainShort writes little-endian snapshots at t=0 and after each step.
// Real heights are little-endian float64 meters, longitude fastest from 0°,
// south to north, as produced by terrain_input.py. No other case reads heights.
func RunTerrainShort(options TerrainShortOptions, heights io.Reader, output io.Writer) error {
	if (options.GridDegrees != 5 && options.GridDegrees != 2.5) || (options.StepSeconds != 450 && options.StepSeconds != 900) {
		return fmt.Errorf("terrain short: use a 5°/2.5° grid and 900/450 s steps")
	}
	if options.DurationSeconds <= 0 || options.DurationSeconds > 3600 || options.DurationSeconds%options.StepSeconds != 0 {
		return fmt.Errorf("terrain short: duration must be a whole number of steps in (0, 3600] s")
	}
	spec := terrainSpec(options.GridDegrees, float64(options.StepSeconds))
	z := make([]float64, spec.cells())
	temperature := standardPressure / dryGasConstant // b=1 on flat ground, like legacy HS94
	unforced := false
	switch options.Case {
	case "old", "zero":
		if heights != nil {
			return fmt.Errorf("terrain short: do not pass heights to a flat case")
		}
	case "mountain":
		if heights != nil {
			return fmt.Errorf("terrain short: mountain is analytic; do not pass a height file")
		}
		unforced, temperature = true, 280
		for j := 0; j < spec.ny; j++ {
			lat := (-90 + (float64(j)+0.5)*options.GridDegrees) * degrees
			for i := 0; i < spec.nx; i++ {
				lon := (float64(i) + 0.5) * options.GridDegrees * degrees
				z[j*spec.nx+i] = 3200 * (0.5 + 0.5*math.Cos(lat)*math.Cos(lat)*math.Sin(2*lon+0.3))
			}
		}
	case "real":
		if heights == nil {
			return fmt.Errorf("terrain short: real needs a verified height file")
		}
		unforced, temperature = true, 280
		if err := binary.Read(heights, binary.LittleEndian, z); err != nil {
			return fmt.Errorf("read terrain heights (float64 meters): %w", err)
		}
		if _, err := io.CopyN(io.Discard, heights, 1); err != io.EOF {
			return fmt.Errorf("terrain height file must have exactly %d values", len(z))
		}
		for cell, value := range z {
			if !(value >= 0 && value <= 8400.703) {
				return fmt.Errorf("terrain height at cell %d outside native range [0, 8400.703] meters: %g", cell, value)
			}
		}
	default:
		return fmt.Errorf("terrain short: unknown case %q", options.Case)
	}

	geometry := newTerrainGeometry(spec, z, temperature)
	theta := make([]float64, spec.cells()*spec.levels())
	for k := range spec.layers {
		for j := 0; j < spec.ny; j++ {
			lat := (-90 + (float64(j)+0.5)*options.GridDegrees) * degrees
			for i := 0; i < spec.nx; i++ {
				lon := (float64(i) + 0.5) * options.GridDegrees * degrees
				index := (k*spec.ny+j)*spec.nx + i
				mode := math.Cos(lat) * (math.Sin(lon) + 0.25*math.Cos(2*lon)*math.Sin(2*lat))
				if options.Case == "old" || options.Case == "zero" {
					theta[index] = spec.refTheta[k] + 0.5*mode
				} else {
					theta[index] = geometry.baseTheta[index]
					if options.Case == "real" {
						theta[index] += 2 * mode / float64(k+1)
					}
				}
			}
		}
	}
	active := geometry
	if options.Case == "old" {
		active = nil
	}
	c, err := newCase(theta, spec, active, unforced)
	if err != nil {
		return err
	}
	if err := c.writeTerrainState(geometry, output); err != nil {
		return err
	}
	for step := 1; step <= options.DurationSeconds/options.StepSeconds; step++ {
		if err := c.advance(step, nil, nil); err != nil {
			return fmt.Errorf("terrain short step %d: %w", step, err)
		}
		if err := c.writeTerrainState(geometry, output); err != nil {
			return fmt.Errorf("terrain short step %d: %w", step, err)
		}
	}
	return nil
}

func (c *caseHS94) writeTerrainState(geometry *terrainGeometry, output io.Writer) error {
	spec := c.grid.spec
	cells, fields := spec.cells(), len(c.theta)
	c.hydrostatic()
	physicalPhi := make([]float64, fields)
	thickness := make([]float64, fields)
	pressure := make([]float64, cells)
	area := make([]float64, cells)
	for cell, ratio := range geometry.ratio {
		pressure[cell] = standardPressure*ratio + c.eta[cell]
		area[cell] = c.grid.rows[cell/spec.nx].area
		for k, dp := range spec.layers {
			index := k*cells + cell
			physicalPhi[index] = geometry.groundPhi[cell] + geometry.isothermalPhi[k] +
				(c.phi[index] - geometry.isoOffset[k]) + geometry.volume[cell]*c.eta[cell]
			thickness[index] = dp * ratio
			if k == 0 {
				thickness[index] += c.eta[cell]
			}
			if !(thickness[index] > 0) {
				return fmt.Errorf("nonpositive pressure thickness at layer %d cell %d", k, cell)
			}
		}
	}
	x, y := make([]float64, fields), make([]float64, fields)
	c.grid.horizontalTransports(c.u, c.v, x, y, true)
	for _, field := range [][]float64{geometry.height, geometry.groundPhi, pressure, c.eta, area,
		c.u, c.v, c.w, c.theta, c.phi, physicalPhi, thickness, x, y} {
		if err := binary.Write(output, binary.LittleEndian, field); err != nil {
			return fmt.Errorf("write terrain state: %w", err)
		}
	}
	return binary.Write(output, binary.LittleEndian, c.mass.Stocks())
}
