package heat

import (
	"fmt"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/transport"
)

// V3BColumn is the one conversion of the pressure and dry-mass words bound
// at birth. DryMassKg excludes the opening PRW; PressurePa is the original
// total surface pressure, not p_dry and not sea-level pressure. Neither is
// rederived from the moving vapor or externally supplied at a later day.
type V3BColumn struct{ DryMassKg, PressurePa float64 }

type V3BThermal struct {
	radiation *V2Radiation
	cells     []model.Cell
	geometry  []geometry
	mesh      model.AirMesh
}

// NewV3BThermal binds the same immutable dry masses to local heat capacity,
// the dry-static energy and vapor-mixing-ratio transport mesh, and the wet
// counterpart. Only total pressure sets the neutral exchange density proxy.
// The caller owns source validation, raw ps/prw precision and birth identity.
func NewV3BThermal(r *V2Radiation, grid model.Grid, columns []V3BColumn) (*V3BThermal, error) {
	if r == nil || r.calendar == nil || r.rows != grid.Rows || grid.Cols != 2*grid.Rows || len(columns) != len(grid.Cells) {
		return nil, fmt.Errorf("heat V3-B: need one fixed atmosphere per cell of the matched orbital grid")
	}
	mesh, err := transport.BuildMesh(grid)
	if err != nil {
		return nil, err
	}
	b := &V3BThermal{radiation: r, cells: slices.Clone(grid.Cells), geometry: make([]geometry, len(columns)), mesh: mesh}
	oldDensity := make([]float64, len(columns))
	newDensity := make([]float64, len(columns))
	for i, c := range columns {
		g, err := dryGeometryV3(grid.Cells[i])
		if err != nil {
			return nil, err
		}
		area := float64(g.area)
		if !finiteV3B(c.PressurePa) || !finiteV3B(c.DryMassKg) || c.PressurePa <= 0 || c.DryMassKg <= 0 {
			return nil, fmt.Errorf("heat V3-B: nonpositive or invalid atmosphere at cell %d", i)
		}
		totalMass := c.PressurePa / gravity * area
		// Zero-vapor columns near equality can differ by an ULP from the
		// source's exact rational-to-binary conversion. Do not change M.
		roundoffLimit := math.Nextafter(math.Nextafter(totalMass, math.Inf(1)), math.Inf(1))
		if !finiteV3B(totalMass) || c.DryMassKg > roundoffLimit {
			return nil, fmt.Errorf("heat V3-B: dry atmosphere exceeds the total surface pressure mass at cell %d", i)
		}
		oldDensity[i] = mesh.Cells[i].MassKg / area
		newDensity[i] = c.DryMassKg / area
		g.capacity[air] = airCp * newDensity[i]
		g.pressurePa = c.PressurePa
		if !finiteV3B(g.capacity[air]) || g.capacity[air] == 0 {
			return nil, fmt.Errorf("heat V3-B: unrepresentable dry heat capacity at cell %d", i)
		}
		b.geometry[i] = g
		b.mesh.Cells[i].MassKg = c.DryMassKg
	}
	// BuildMesh supplies the original ordered faces, seam and spherical
	// length/distance factor. Its only density factor is the arithmetic mean
	// of the adjacent columns. Replace that factor, not geometry or D.
	for i, f := range b.mesh.Faces {
		oldPair := oldDensity[f.From] + oldDensity[f.To]
		newPair := newDensity[f.From] + newDensity[f.To]
		b.mesh.Faces[i].FactorKgPerM2 *= newPair / oldPair
		if k := b.mesh.Faces[i].FactorKgPerM2; !finiteV3B(k) || k <= 0 {
			return nil, fmt.Errorf("heat V3-B: unrepresentable dry face factor %d", i)
		}
	}
	return b, nil
}

// AirMesh returns a copy. Neither the transport solver nor the caller can
// mutate the atmosphere already bound to local heat physics.
func (b *V3BThermal) AirMesh() model.AirMesh {
	m := b.mesh
	m.Cells = slices.Clone(m.Cells)
	m.Faces = slices.Clone(m.Faces)
	return m
}

// BirthAir replaces only A's opening air sensible energy. The continuous
// temperature profile is the same as Initialize, not its reported mK nor
// any target climate temperature. It refuses a later A state or wrong cell.
func (b *V3BThermal) BirthAir(cell model.Cell, opening model.Energy) (model.Energy, error) {
	g, err := b.localGeometry(cell)
	if err != nil {
		return model.Energy{}, err
	}
	a, err := Initialize(cell, model.Forcing{})
	if err != nil || opening != a.Air {
		return model.Energy{}, fmt.Errorf("heat V3-B: air does not match A's unforced birth profile")
	}
	old, err := dryGeometryV3(cell)
	if err != nil {
		return model.Energy{}, err
	}
	sinLat := math.Sin(float64(cell.LatitudeMilliDeg) * degrees / 1000)
	sinLat2 := sinLat * sinLat
	temperature := 288 - 42*sinLat2 - lapseKPerM*old.heightMeanM
	if amount(old.capacity[air]*temperature, old.area) != opening {
		return model.Energy{}, fmt.Errorf("heat V3-B: continuous opening temperature does not reproduce A")
	}
	return amount(g.capacity[air]*temperature, g.area), nil
}

// JanuaryBirthAir converts an explicitly selected D0 temperature to the
// already bound B dry-air heat capacity. There is no daily temperature
// forcing or subsequent restoration to this opening.
func (b *V3BThermal) JanuaryBirthAir(cell model.Cell, mk int32) (model.Energy, error) {
	g, err := b.localGeometry(cell)
	if err != nil {
		return model.Energy{}, err
	}
	if mk < 173150 || mk > 338150 {
		return model.Energy{}, fmt.Errorf("heat V3-B: January birth air %d mK outside fixed bounds", mk)
	}
	return amount(g.capacity[air]*(float64(mk)/1000), g.area), nil
}

func (b *V3BThermal) localGeometry(cell model.Cell) (geometry, error) {
	if b == nil || cell.Row < 0 || cell.Row >= b.mesh.Rows || cell.Col < 0 || cell.Col >= b.mesh.Cols {
		return geometry{}, fmt.Errorf("heat V3-B: no bound atmosphere at that cell")
	}
	i := cell.Row*b.mesh.Cols + cell.Col
	if b.cells[i] != cell {
		return geometry{}, fmt.Errorf("heat V3-B: cell differs from the exact birth geometry")
	}
	return b.geometry[i], nil
}

func finiteV3B(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
