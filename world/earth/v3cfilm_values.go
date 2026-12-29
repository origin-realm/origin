package earth

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

type v3CFilmCell struct {
	AirMK          int32
	LandSnowKg     int64
	FixedIceSnowKg int64
	SeaIceKg       int64
	LivePlantKgC   int64
	LandWaterKg    int64
	SeaSurfaceMK   *int32
}

type v3CFilmSupport struct {
	CellM2, BareLandM2, LandSnowM2, ShelfM2, CertifiedSeaM2 int64
	CertifiedSeaNodes                                       int
}

type v3CFilmLayout struct {
	support []v3CFilmSupport
	fixed   []water.IceSupport
	wet     []wetstep.Support
}

func newV3CFilmLayout(grid model.Grid, fixed []water.IceSupport, wet []wetstep.Support) (v3CFilmLayout, error) {
	layout := v3CFilmLayout{support: make([]v3CFilmSupport, len(grid.Cells)), fixed: fixed, wet: wet}
	for i, cell := range grid.Cells {
		bare := cell.BareLandAreaM2()
		layout.support[i] = v3CFilmSupport{CellM2: cell.AreaM2, BareLandM2: bare, LandSnowM2: bare}
	}
	for _, ice := range fixed {
		if ice.Cell < 0 || ice.Cell >= len(layout.support) || ice.AreaM2 <= 0 {
			return v3CFilmLayout{}, fmt.Errorf("earth film: invalid fixed-snow support %d", ice.ID)
		}
		cell := &layout.support[ice.Cell]
		switch ice.Kind {
		case water.GroundedIceSupport:
			cell.LandSnowM2 += ice.AreaM2
		case water.ShelfIceSupport:
			cell.ShelfM2 += ice.AreaM2
		default:
			return v3CFilmLayout{}, fmt.Errorf("earth film: unknown fixed-snow support %d", ice.ID)
		}
	}
	for i, node := range wet {
		if node.Cell < 0 || node.Cell >= len(layout.support) || node.AreaM2 <= 0 {
			return v3CFilmLayout{}, fmt.Errorf("earth film: invalid wet support %d", i)
		}
		if node.Class == wetstep.CertifiedOpen {
			layout.support[node.Cell].CertifiedSeaM2 += node.AreaM2
			layout.support[node.Cell].CertifiedSeaNodes++
		}
	}
	for i, cell := range layout.support {
		if cell.CellM2 <= 0 || cell.LandSnowM2 < cell.BareLandM2 || cell.BareLandM2 < 0 || cell.ShelfM2 < 0 || cell.CertifiedSeaM2 < 0 ||
			cell.LandSnowM2+cell.ShelfM2+cell.CertifiedSeaM2 > cell.CellM2 {
			return v3CFilmLayout{}, fmt.Errorf("earth film: conflicting layer supports at cell %d", i)
		}
	}
	return layout, nil
}

// values retains paid interval skin data separately from the closing water
// inventory. A mixed cell has no single original skin value to copy.
func (l v3CFilmLayout) values(result cloudc.DayResult) ([]v3CFilmCell, error) {
	if len(result.Trace.Cells) != len(l.support) {
		return nil, fmt.Errorf("earth film: actual cloud trace is incomplete")
	}
	return l.valuesForCore(result.State.Core, result.Trace.CoreResult.Trace.Prepared.Surface, func(i int) (int32, error) {
		column := result.Trace.Cells[i]
		if column.Cell != i {
			return 0, fmt.Errorf("earth film: actual closing temperature belongs to a different cell")
		}
		return filmAirMK(column.AfterAirK)
	})
}

func (l v3CFilmLayout) valuesForCore(core v3.State, thermal []heat.SurfaceResultV3, air func(int) (int32, error)) ([]v3CFilmCell, error) {
	if len(thermal) != len(l.support) {
		return nil, fmt.Errorf("earth film: actual wet surface trace is incomplete")
	}
	film, err := l.masses(core)
	if err != nil {
		return nil, err
	}
	for i := range film {
		temperature, err := air(i)
		if err != nil || temperature <= 0 {
			return nil, fmt.Errorf("earth film: actual closing temperature for cell %d is invalid", i)
		}
		film[i].AirMK = temperature
	}
	for cell, result := range thermal {
		if l.support[cell].CertifiedSeaNodes != 1 {
			continue
		}
		for _, receipt := range result.Wet {
			if receipt.Node < 0 || receipt.Node >= len(l.wet) || l.wet[receipt.Node].Cell != cell {
				return nil, fmt.Errorf("earth film: wet trace is on the wrong cell %d", cell)
			}
			if l.wet[receipt.Node].Class == wetstep.CertifiedOpen && receipt.LiquidSkinMK > 0 && receipt.Closing.Column.LiquidKg > 0 {
				temperature := receipt.LiquidSkinMK
				film[cell].SeaSurfaceMK = &temperature
			}
		}
	}
	return film, nil
}

func (l v3CFilmLayout) birth(state cloudc.State, columns []cloudc.BColumn) ([]v3CFilmCell, error) {
	return l.birthFromCore(state.Core, columns)
}

func (l v3CFilmLayout) birthFromCore(core v3.State, columns []cloudc.BColumn) ([]v3CFilmCell, error) {
	film, err := l.masses(core)
	if err != nil {
		return nil, err
	}
	if len(columns) != len(film) {
		return nil, fmt.Errorf("earth film: atmospheric birth geometry is incomplete")
	}
	for i, column := range columns {
		k, err := cloud.AirTemperatureK(column.Geometry, core.Dry[i].Heat.Air)
		if err != nil {
			return nil, fmt.Errorf("earth film: birth air for cell %d: %w", i, err)
		}
		film[i].AirMK, err = filmAirMK(k)
		if err != nil {
			return nil, err
		}
	}
	// Birth has no paid interval and therefore no sea-skin temperature.
	return film, nil
}

func (l v3CFilmLayout) masses(core v3.State) ([]v3CFilmCell, error) {
	if len(core.Dry) != len(l.support) || len(core.Ice) != len(l.fixed) || len(core.Wet.Nodes) != len(l.wet) {
		return nil, fmt.Errorf("earth film: closing source pools are incomplete")
	}
	film := make([]v3CFilmCell, len(l.support))
	for i, dry := range core.Dry {
		if dry.Water.Snow.Kg < 0 || dry.Water.SoilLiquidKg < 0 || dry.Flora.LiveKgC < 0 {
			return nil, fmt.Errorf("earth film: invalid closing mass at cell %d", i)
		}
		film[i] = v3CFilmCell{LandSnowKg: dry.Water.Snow.Kg, LivePlantKgC: dry.Flora.LiveKgC, LandWaterKg: dry.Water.SoilLiquidKg}
	}
	for i, ice := range core.Ice {
		support := l.fixed[i]
		if ice.SupportID != support.ID {
			return nil, fmt.Errorf("earth film: fixed-snow pool does not match its support %d", support.ID)
		}
		cell := &film[support.Cell]
		mass := &cell.LandSnowKg
		if support.Kind == water.ShelfIceSupport {
			mass = &cell.FixedIceSnowKg
		}
		if err := addV3FilmMass(mass, ice.Snow.Kg); err != nil {
			return nil, err
		}
	}
	for node, wet := range core.Wet.Nodes {
		support := l.wet[node]
		if support.Class == wetstep.CertifiedOpen {
			if err := addV3FilmMass(&film[support.Cell].SeaIceKg, wet.Column.IceKg); err != nil {
				return nil, err
			}
		}
	}
	return film, nil
}

func filmAirMK(k float64) (int32, error) {
	mk := math.Round(k * 1000)
	if mk <= 0 || mk > math.MaxInt32 || math.IsNaN(mk) {
		return 0, fmt.Errorf("earth film: invalid actual air temperature")
	}
	return int32(mk), nil
}

func addV3FilmMass(total *int64, kg int64) error {
	if kg < 0 || *total > math.MaxInt64-kg {
		return fmt.Errorf("earth film: invalid or overflowing mass observation")
	}
	*total += kg
	return nil
}
