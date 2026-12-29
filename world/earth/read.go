package earth

import (
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean"
)

type Coordinates struct {
	Rows                    int    `json:"rows"`
	Cols                    int    `json:"cols"`
	Order                   string `json:"order"`
	SouthEdgeMilliDeg       int32  `json:"south_edge_millideg"`
	WestEdgeMilliDegEast    int32  `json:"west_edge_millideg_east"`
	LatitudeStepMilliDeg    int32  `json:"latitude_step_millideg"`
	LongitudeStepMilliDeg   int32  `json:"longitude_step_millideg"`
	DynamicExpansionEnabled bool   `json:"dynamic_expansion_enabled"`
}

func coordinatesFor(layout model.Grid) Coordinates {
	return Coordinates{
		Rows: layout.Rows, Cols: layout.Cols, Order: "latitude-south-to-north, longitude-0-to-360-east, row-major",
		SouthEdgeMilliDeg: -90_000, WestEdgeMilliDegEast: 0,
		LatitudeStepMilliDeg: int32(180_000 / layout.Rows), LongitudeStepMilliDeg: int32(360_000 / layout.Cols),
	}
}

type CellRead struct {
	Row                   int                `json:"row"`
	Col                   int                `json:"col"`
	LatitudeMilliDeg      int32              `json:"latitude_millideg"`
	LongitudeMilliDegEast int32              `json:"longitude_millideg_east"`
	AreaM2                int64              `json:"area_m2"`
	ElevationDM           int32              `json:"elevation_dm"`
	LandElevationDM       int32              `json:"land_elevation_dm"`
	RawLandPPM            int32              `json:"raw_land_ppm"`
	RawIcePPM             int32              `json:"raw_ice_ppm"`
	LandIceM2             int64              `json:"land_ice_m2"`
	UncoveredLandM2       int64              `json:"uncovered_land_m2"`
	NonLandFixedIceM2     int64              `json:"nonland_fixed_ice_m2"`
	OpenSeaM2             int64              `json:"open_sea_m2"`
	Temperature           model.Temperatures `json:"temperature"`
	Heat                  model.HeatState    `json:"sensible_heat"`
	Water                 model.WaterState   `json:"water"`
	Flora                 model.FloraState   `json:"flora"`
	SeaSurfaceMM          int64              `json:"sea_surface_anomaly_mm"`
	SurfaceSWMilliWPerM2  *int32             `json:"surface_sw_mw_per_m2"`
	TOASWMilliWPerM2      *int32             `json:"toa_sw_mw_per_m2"`
}

type Frame struct {
	Schema              string               `json:"schema"`
	Day                 int                  `json:"day"`
	Calendar            Calendar             `json:"calendar"`
	ClockSeconds        int64                `json:"clock_seconds"`
	Coordinates         Coordinates          `json:"coordinates"`
	Source              Source               `json:"source"`
	StateSHA256         string               `json:"state_sha256"`
	CutAnchor           chronos.PrefixAnchor `json:"cut_anchor"`
	VerifiedArchiveHead chronos.PrefixAnchor `json:"verified_archive_head"`
	Cells               []CellRead           `json:"cells"`
}

// Read verifies the native journal to its inspected head and returns the
// requested committed day's frame, not a mutable live view or a resident
// percept. Checkpoint files are expendable and cannot authorize a read.
func (r Runner) Read(day int) (Frame, error) {
	if day < 0 || day > maxRunDays {
		return Frame{}, fmt.Errorf("earth: invalid read day %d", day)
	}
	a, err := r.open(day, false)
	if err != nil {
		return Frame{}, err
	}
	history, err := a.native.Verify()
	if err != nil {
		return Frame{}, err
	}
	if day > len(history.Days) || len(a.sim.captured) != len(a.sim.input.Grid.Cells) {
		return Frame{}, fmt.Errorf("earth: day %d is not committed; verified through day %d", day, len(history.Days))
	}
	receipt := history.Initial
	if day > 0 {
		receipt = history.Days[day-1]
	}
	return Frame{
		Schema: "soliii.globe.read.v1", Day: day, Calendar: calendarFor(day), ClockSeconds: int64(day) * model.SecondsPerDay,
		Coordinates: coordinatesFor(a.sim.input.Grid), Source: a.source, StateSHA256: receipt.StateSHA256,
		CutAnchor: history.Cuts[day], VerifiedArchiveHead: history.Head, Cells: a.sim.captured,
	}, nil
}

func (s *simulation) capture(day int) ([]CellRead, error) {
	layout := s.input.Grid
	cells := make([]CellRead, len(layout.Cells))
	for index := range cells {
		cell, err := s.captureOne(day, index)
		if err != nil {
			return nil, err
		}
		cells[index] = cell
	}
	return cells, nil
}

func (s *simulation) captureOne(day, index int) (CellRead, error) {
	layout := s.input.Grid
	longitudeStep := int32(360_000 / layout.Cols)
	cell := layout.Cells[index]
	state := s.current[index]
	initialWater := s.initial[index].Water
	level, err := ocean.SeaSurfaceMM(cell, state.Water.OceanLiquidKg, state.Water.SeaIceKg, initialWater.OceanLiquidKg, initialWater.SeaIceKg)
	if err != nil {
		return CellRead{}, fmt.Errorf("earth: read sea surface for cell %d: %w", index, err)
	}
	var t model.Temperatures
	var groundSW, toaSW *int32
	if day == 0 {
		t, err = heat.Temperatures(cell, state.Heat)
		if err != nil {
			return CellRead{}, fmt.Errorf("earth: read initial temperature for cell %d: %w", index, err)
		}
	} else {
		diagnostic := s.daily[index].Heat
		t = diagnostic.Temp
		groundSW = &diagnostic.SurfaceSWMilliWPerM2
		toaSW = &diagnostic.TOASWMilliWPerM2
	}
	openSea := cell.OceanAreaM2() - cell.NonLandIceM2
	return CellRead{
		Row: cell.Row, Col: cell.Col, LatitudeMilliDeg: cell.LatitudeMilliDeg,
		LongitudeMilliDegEast: int32(cell.Col)*longitudeStep + longitudeStep/2,
		AreaM2:                cell.AreaM2, ElevationDM: cell.ElevationDM, LandElevationDM: cell.LandElevationDM,
		RawLandPPM: cell.LandPPM, RawIcePPM: cell.IcePPM, LandIceM2: cell.LandAreaM2() - cell.BareLandAreaM2(),
		UncoveredLandM2: cell.BareLandAreaM2(), NonLandFixedIceM2: cell.NonLandIceM2, OpenSeaM2: openSea,
		Temperature: t, Heat: state.Heat, Water: state.Water, Flora: state.Flora, SeaSurfaceMM: level,
		SurfaceSWMilliWPerM2: groundSW, TOASWMilliWPerM2: toaSW,
	}, nil
}
