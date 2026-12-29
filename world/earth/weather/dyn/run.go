package dyn

import (
	"fmt"
	"io"
	"math"

	"github.com/origin-realm/origin/world/earth/weather/dyn/internal/drymass"
	"github.com/origin-realm/origin/world/earth/weather/dyn/internal/filter"
	"github.com/origin-realm/origin/world/earth/weather/dyn/internal/pressure"
)

type caseHS94 struct {
	grid                  mesh
	weights               hydrostaticWeights
	pressure              *pressure.Solver
	filters               *filter.Filters
	momentum              momentum
	thermal               thermal
	mass                  *drymass.Ledger
	sealedUS              int64
	theta                 []float64
	u, v, w, phi          []float64
	eta, implicitPressure []float64
	unforced              bool
}

func newHS94(input io.Reader, spec caseSpec) (*caseHS94, error) {
	theta, err := readInitialTheta(input, spec)
	if err != nil {
		return nil, err
	}
	return newCase(theta, spec, nil, false)
}

func newCase(theta []float64, spec caseSpec, terrain *terrainGeometry, unforced bool) (*caseHS94, error) {
	cells, fields := spec.cells(), len(theta)
	c := &caseHS94{grid: newMesh(spec), weights: newHydrostaticWeights(spec), theta: theta,
		momentum: newMomentum(spec), u: make([]float64, fields), v: make([]float64, fields),
		w: make([]float64, fields), phi: make([]float64, fields), eta: make([]float64, cells),
		implicitPressure: make([]float64, cells), unforced: unforced}
	c.grid.terrain = terrain
	nx, ny, nz := spec.nx, spec.ny, spec.levels()
	area := make([]float64, ny+1)
	dxCenter, dxCorner := make([]float64, ny+1), make([]float64, ny+1)
	center, south := make([]float64, ny+1), make([]float64, ny+1)
	for j, row := range c.grid.rows {
		area[j], dxCenter[j], dxCorner[j] = row.area, row.dxCenter, row.dxCorner
		center[j], south[j] = row.center, row.south
	}
	c.pressure = pressure.New(nx, ny, spec.tileRows, spec.dt, spec.layers, 1, c.grid.dy, area, dxCenter, dxCorner)
	c.filters = filter.New(nx, ny, nz, spec.dt, center[:ny], south)
	c.thermal = newThermal(&c.grid)
	var err error
	if terrain == nil {
		c.mass, err = drymass.New(nx, ny, spec.layers, area[:ny])
	} else {
		c.pressure.UseTerrain(spec.layers, area, dxCenter, dxCorner, c.grid.dy,
			terrain.xRatio, terrain.yRatio, terrain.volume)
		c.mass, err = drymass.NewTerrain(nx, ny, spec.layers, area[:ny], terrain.ratio)
	}
	if err != nil {
		return nil, fmt.Errorf("HS94 initialize dry mass: %w", err)
	}
	return c, nil
}

// Dump receives a synchronous view of a diagnostic field. A caller that wants
// to keep the values must copy them before returning. No dump is needed by the
// simulation or by the monitor comparison.
type Dump func(step int, field string, data []float64) error

// RunHS94 advances the dry 128×64×5 Held–Suarez case with 450-second steps.
func RunHS94(input io.Reader, output, summaries, seals io.Writer, steps int, dump Dump) error {
	if steps < 1 || steps > 10 {
		return fmt.Errorf("HS94 short case: steps must be in [1,10]")
	}
	c, err := newHS94(input, shortSpec())
	if err != nil {
		return err
	}
	m := monitor{out: output}
	c.grid.monitorGrid(&m)
	c.monitorState(&m, 0)
	for step := 1; step <= steps; step++ {
		if err := c.advance(step, &m, dump); err != nil {
			return fmt.Errorf("HS94 step %d: %w", step, err)
		}
		c.monitorState(&m, step)
		if timeUS := int64(step) * timeStep * 1_000_000; timeUS%hourUS == 0 {
			c.sealedUS = timeUS
			if seals != nil {
				if err := c.writeSummary(seals, step, c.maximumWind()); err != nil {
					return fmt.Errorf("write HS94 hourly seal: %w", err)
				}
			}
		}
		if summaries != nil {
			if err := c.writeSummary(summaries, step, c.maximumWind()); err != nil {
				return err
			}
		}
		if m.err != nil {
			return fmt.Errorf("write HS94 monitor: %w", m.err)
		}
	}
	return nil
}

func (c *caseHS94) advance(step int, m *monitor, dump Dump) error {
	c.hydrostatic()
	mom := &c.momentum
	mom.predict(&c.grid, c.u[:], c.v[:], c.w[:], c.phi[:], c.theta, step-1)
	residual := 0.0
	if c.grid.terrain == nil {
		residual, _ = c.pressure.SolveLayers(c.eta[:], c.eta[:], mom.transportX[:], mom.transportY[:], c.implicitPressure[:])
	} else if !c.pressure.SolveTerrain(c.eta, mom.transportX, mom.transportY, c.implicitPressure) {
		return fmt.Errorf("terrain surface pressure did not converge")
	}
	if m != nil && m.err == nil {
		_, m.err = fmt.Fprintf(m.out, "cg2d_init_res = %.14E\n", residual)
	}
	mom.correct(&c.grid, c.u[:], c.v[:], c.implicitPressure[:])
	if dump != nil {
		for _, field := range []struct {
			name string
			data []float64
		}{{"PH", c.phi[:]}, {"Ustar", mom.gu[:]}, {"Vstar", mom.gv[:]},
			{"pressure", c.implicitPressure[:]}, {"Ucorrected", c.u[:]}, {"Vcorrected", c.v[:]}} {
			if err := dump(step, field.name, field.data); err != nil {
				return err
			}
		}
	}
	c.filters.Momentum(c.u[:], c.v[:])
	c.grid.horizontalTransports(c.u[:], c.v[:], mom.transportX[:], mom.transportY[:], true)
	c.grid.continuity(c.eta[:], c.w[:], mom.transportX[:], mom.transportY[:])
	if err := c.mass.Step(c.grid.spec.dt, mom.transportX, mom.transportY, c.w); err != nil {
		return fmt.Errorf("settle dry face masses: %w", err)
	}
	c.grid.horizontalTransports(c.u[:], c.v[:], mom.transportX[:], mom.transportY[:], false)
	c.thermal.step(&c.grid, c.theta, c.w[:], mom.transportX[:], mom.transportY[:], step-1, c.unforced)
	if dump != nil {
		if err := dump(step, "Tbefore", c.theta); err != nil {
			return err
		}
	}
	c.filterTheta()
	for _, field := range []struct {
		name string
		data []float64
	}{{"Eta", c.eta[:]}, {"U", c.u[:]}, {"V", c.v[:]}, {"W", c.w[:]}, {"T", c.theta}} {
		for _, value := range field.data {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return fmt.Errorf("non-finite %s", field.name)
			}
		}
		if dump != nil {
			if err := dump(step, field.name, field.data); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *caseHS94) hydrostatic() {
	if t := c.grid.terrain; t != nil {
		t.hydrostatic(c.grid.spec, c.weights, c.theta, c.phi)
	} else {
		c.weights.hydrostatic(c.grid.spec, c.theta, c.phi)
	}
}

func (c *caseHS94) filterTheta() {
	t := c.grid.terrain
	if t == nil {
		c.filters.Tracer(c.theta)
		return
	}
	// The reference filter should be the identity on an exactly uniform
	// level. Avoid sending a column-isothermal rest state through the FFT.
	balanced := true
	for i := range c.theta {
		balanced = balanced && c.theta[i] == t.baseTheta[i]
	}
	if balanced {
		return
	}
	// Keep the horizontally uniform part in the field, just as on the flat
	// grid. Only remove the topography-dependent offset before smoothing.
	for i := range c.theta {
		c.theta[i] -= t.thetaOffset[i]
	}
	c.filters.Tracer(c.theta)
	for i := range c.theta {
		c.theta[i] += t.thetaOffset[i]
	}
}
