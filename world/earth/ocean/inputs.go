// Package ocean reads the local ice-age input pack and provides sea-surface accounting.
package ocean

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	ManifestFile      = "manifest.json"
	IcePartitionUpper = "raw_min_land_ice_upper_bound"
	IcePartitionJoint = "ice6gc_joint_point_mask"
	gridOrder         = "Latitude south to north, longitude eastward from 0 degrees"
	earthRadiusM      = 6_371_000
	wholePPM          = 1_000_000
)

// FieldAudit describes a verified binary payload in its original integer units.
type FieldAudit struct {
	Name, SHA256, Type, Unit string
	Shape                    []int
	Min, Max                 int64
}

// InputDiagnostics reports real properties of the input, without correcting it.
// Monthly counts refer to the layout on disk, before fine-grid nearest-neighbor mapping.
type InputDiagnostics struct {
	MonthlySourceCells           int
	NegativeEvapSamples          int
	SnowExceedsPrecipSamples     int
	MaxSnowExcessRaw             int32
	IceCoverExceedsLandCells     int
	IceCoverExcessAreaM2         float64
	MixedLandElevationProxyCells int
	JointClassAreaM2             [4]int64 // Land ice, land without ice, nonland ice, open sea.
	JointLandMaxDeltaPPM         int32
	JointIceMaxDeltaPPM          int32
	LandIceUpperBoundAreaM2      float64
}

// Inputs holds verified ice-age reconstructions and model climatology, not observations.
// IcePPM is the raw ice-cover mask, not a measured land/ice overlap or sea ice.
// Wind is scalar surface speed only; neither wind direction nor ocean flow is supplied.
type Inputs struct {
	Grid              model.Grid
	ManifestSHA256    string
	Files             []string // Sorted basenames of digest-checked binary payloads; excludes ManifestFile.
	FieldAudits       []FieldAudit
	IcePartition      string
	JointMaskSHA256   string
	JointSourceSHA256 string
	MaskFiles         []string // Digest-checked joint payloads for the selected resolution.
	JointFieldAudits  []FieldAudit
	Diagnostics       InputDiagnostics

	monthly      []model.Forcing
	climateIndex []int32 // nil when the climate grid is the world grid
}

type manifest struct {
	Order       string                `json:"order"`
	Files       map[string]fieldEntry `json:"files"`
	ClimateGrid struct {
		Latitude  []float64 `json:"latitude"`
		Longitude []float64 `json:"longitude"`
	} `json:"climate_grid"`
}

type fieldEntry struct {
	Shape  []int  `json:"shape"`
	Type   string `json:"dtype"`
	Unit   string `json:"unit"`
	SHA256 string `json:"sha256"`
}

type fieldSpec struct {
	name, dataType, unit string
	shape                []int
	min, max             int64
}

type forcingSpec struct {
	name, unit string
	min, max   int64
	assign     func(*model.Forcing, int32)
}

var forcingFields = []forcingSpec{
	{"monthly_tas.i4", "mK", 100_000, 400_000, func(f *model.Forcing, v int32) { f.TASMk = v }},
	{"monthly_pr.i4", "kg m-2 s-1 *1e9", 0, 10_000_000, func(f *model.Forcing, v int32) { f.PR = v }},
	{"monthly_prsn.i4", "kg m-2 s-1 *1e9", 0, 10_000_000, func(f *model.Forcing, v int32) { f.PRSN = v }},
	{"monthly_evspsbl.i4", "kg m-2 s-1 *1e9", -10_000_000, 10_000_000, func(f *model.Forcing, v int32) { f.Evap = v }},
	{"monthly_rsds.i4", "mW m-2", 0, 1_500_000, func(f *model.Forcing, v int32) { f.RSDSMwM2 = v }},
	{"monthly_sfcWind.i4", "mm s-1", 0, 200_000, func(f *model.Forcing, v int32) { f.WindMmS = v }},
	{"monthly_huss.i4", "kg/kg *1e7", 0, 10_000_000, func(f *model.Forcing, v int32) { f.Huss1e7 = v }},
}

// Load reads a pack without the supplementary mask. In this explicit legacy
// mode, min(land, ice) is an upper bound on their overlap, not joint data.
func Load(inputDir string) (*Inputs, error) {
	return LoadWithMask(inputDir, "")
}

// LoadWithMask verifies and reads exactly one input pack. The manifest selects a 5° or 0.5° grid by its land field shape.
// The fine grid uses 1.5°×2° climate via nearest-neighbor
// index; it is not downscaled. A nonempty maskDir must contain a valid joint
// mask for the selected pack; invalid or missing data never fall back to min.
func LoadWithMask(inputDir, maskDir string) (*Inputs, error) {
	data, err := os.ReadFile(filepath.Join(inputDir, ManifestFile))
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("read %s: %w", ManifestFile, err)
	}
	if m.Order != gridOrder {
		return nil, fmt.Errorf("unsupported grid order %q", m.Order)
	}
	var rows, cols int
	switch shape := m.Files["land_ppm.i4"].Shape; {
	case slices.Equal(shape, []int{36, 72}):
		rows, cols = 36, 72
	case slices.Equal(shape, []int{360, 720}):
		rows, cols = 360, 720
	default:
		return nil, fmt.Errorf("unsupported world grid shape %v", shape)
	}
	if len(m.Files) != 12 {
		return nil, fmt.Errorf("input manifest has %d files, want 12", len(m.Files))
	}
	digest := sha256.Sum256(data)
	in := &Inputs{
		Grid:           model.Grid{Rows: rows, Cols: cols, Cells: make([]model.Cell, rows*cols)},
		ManifestSHA256: hex.EncodeToString(digest[:]),
		IcePartition:   IcePartitionUpper,
	}
	if err := in.readGrid(inputDir, m); err != nil {
		return nil, err
	}
	if maskDir != "" {
		if err := in.readJointMask(maskDir); err != nil {
			return nil, err
		}
	}
	if err := in.readClimate(inputDir, m); err != nil {
		return nil, err
	}
	if err := setRunoffDestinations(&in.Grid); err != nil {
		return nil, err
	}
	slices.SortFunc(in.FieldAudits, func(a, b FieldAudit) int {
		return cmp.Compare(a.Name, b.Name)
	})
	in.Files = make([]string, len(in.FieldAudits))
	for i, audit := range in.FieldAudits {
		in.Files[i] = audit.Name
	}
	return in, nil
}

// At returns unaltered monthly data for a valid zero-based cell and month.
// The caller is responsible for staying within Grid.Cells and January=0...December=11.
func (in *Inputs) At(cell, month int) model.Forcing {
	if in.climateIndex != nil {
		cell = int(in.climateIndex[cell])
	}
	size := in.Diagnostics.MonthlySourceCells
	start := month * size
	return in.monthly[start : start+size][cell]
}

func (in *Inputs) readGrid(dir string, m manifest) error {
	rows, cols := in.Grid.Rows, in.Grid.Cols
	shape := []int{rows, cols}
	areaShape := shape
	fine := rows == 360
	if fine {
		areaShape = []int{rows}
	}
	areas, err := in.readField(dir, m, fieldSpec{"cell_area_m2.i8", "<i8", "m2", areaShape, 1, 510_065_000_000_000})
	if err != nil {
		return err
	}
	elevation, err := in.readField(dir, m, fieldSpec{"elevation_dm.i4", "<i4", "dm", shape, -200_000, 200_000})
	if err != nil {
		return err
	}
	land, err := in.readField(dir, m, fieldSpec{"land_ppm.i4", "<i4", "ppm", shape, 0, wholePPM})
	if err != nil {
		return err
	}
	ice, err := in.readField(dir, m, fieldSpec{"ice_ppm.i4", "<i4", "ppm", shape, 0, wholePPM})
	if err != nil {
		return err
	}
	var landElevation []int64
	if !fine {
		landElevation, err = in.readField(dir, m, fieldSpec{"land_elevation_dm.i4", "<i4", "dm", shape, -200_000, 200_000})
		if err != nil {
			return err
		}
	}
	expectedAreas := latitudeAreas(rows, cols)
	for i := range in.Grid.Cells {
		row, col := i/cols, i%cols
		areaIndex := i
		// Each 5° cell sums 100 independently rounded 0.5° areas.
		areaTolerance := 50.001
		if fine {
			areaIndex = row
			areaTolerance = 0.501
		}
		area := areas[areaIndex]
		if math.Abs(float64(area)-expectedAreas[row]) > areaTolerance {
			return fmt.Errorf("cell_area_m2.i8 row %d col %d: %d m² inconsistent with latitude", row, col, area)
		}
		landZ := int64(0)
		if landElevation != nil {
			landZ = landElevation[i]
			if land[i] == 0 && landZ != 0 {
				return fmt.Errorf("land_elevation_dm.i4 cell %d has land elevation but no land", i)
			}
		} else if land[i] > 0 {
			// No separate land-only elevation exists in the fine pack.
			landZ = elevation[i]
			if land[i] < wholePPM {
				in.Diagnostics.MixedLandElevationProxyCells++
			}
		}
		in.Grid.Cells[i] = model.Cell{
			Row: row, Col: col, GridRows: rows,
			LatitudeMilliDeg: int32(-90_000 + (2*row+1)*90_000/rows),
			AreaM2:           area,
			ElevationDM:      int32(elevation[i]),
			LandElevationDM:  int32(landZ),
			LandPPM:          int32(land[i]),
			IcePPM:           int32(ice[i]),
		}
		if ice[i] > land[i] {
			in.Diagnostics.IceCoverExceedsLandCells++
			in.Diagnostics.IceCoverExcessAreaM2 += float64(area) * float64(ice[i]-land[i]) / wholePPM
		}
		in.Diagnostics.LandIceUpperBoundAreaM2 += float64(area) * float64(min(ice[i], land[i])) / wholePPM
	}
	return nil
}

func latitudeAreas(rows, cols int) []float64 {
	areas := make([]float64, rows)
	width := 2 * math.Pi / float64(cols)
	step := math.Pi / float64(rows)
	for row := range areas {
		low := -math.Pi/2 + float64(row)*step
		areas[row] = earthRadiusM * earthRadiusM * width * (math.Sin(low+step) - math.Sin(low))
	}
	return areas
}

func (in *Inputs) readClimate(dir string, m manifest) error {
	rows, cols := in.Grid.Rows, in.Grid.Cols
	if rows == 360 {
		var err error
		in.climateIndex, err = in.readClimateIndex(dir, m)
		if err != nil {
			return err
		}
		rows, cols = 120, 180
	}
	in.Diagnostics.MonthlySourceCells = rows * cols
	in.monthly = make([]model.Forcing, 12*rows*cols)
	for _, f := range forcingFields {
		values, err := in.readField(dir, m, fieldSpec{f.name, "<i4", f.unit, []int{12, rows, cols}, f.min, f.max})
		if err != nil {
			return err
		}
		for sample, value := range values {
			f.assign(&in.monthly[sample], int32(value))
		}
	}
	for _, forcing := range in.monthly {
		if forcing.Evap < 0 {
			in.Diagnostics.NegativeEvapSamples++
		}
		if forcing.PRSN > forcing.PR {
			in.Diagnostics.SnowExceedsPrecipSamples++
			in.Diagnostics.MaxSnowExcessRaw = max(in.Diagnostics.MaxSnowExcessRaw, forcing.PRSN-forcing.PR)
		}
	}
	return nil
}

func (in *Inputs) readClimateIndex(dir string, m manifest) ([]int32, error) {
	const rows, cols = 360, 720
	lat, lon := m.ClimateGrid.Latitude, m.ClimateGrid.Longitude
	if len(lat) != 120 || len(lon) != 180 {
		return nil, fmt.Errorf("unexpected native climate axes %d×%d", len(lat), len(lon))
	}
	for i, value := range lat {
		if value != -89.25+1.5*float64(i) {
			return nil, fmt.Errorf("native climate latitude[%d]=%v does not match south-to-north axis", i, value)
		}
	}
	for i, value := range lon {
		if value != 2*float64(i) {
			return nil, fmt.Errorf("native climate longitude[%d]=%v does not match eastward axis from zero", i, value)
		}
	}
	values, err := in.readField(dir, m, fieldSpec{"climate_cell_index.i4", "<i4", "index", []int{rows, cols}, 0, 120*180 - 1})
	if err != nil {
		return nil, err
	}
	latIndex := make([]int, rows)
	lonIndex := make([]int, cols)
	for row := range latIndex {
		latIndex[row] = nearestAxis(-89.75+0.5*float64(row), lat, false)
	}
	for col := range lonIndex {
		lonIndex[col] = nearestAxis(0.25+0.5*float64(col), lon, true)
	}
	index := make([]int32, len(values))
	for i, value := range values {
		want := latIndex[i/cols]*len(lon) + lonIndex[i%cols]
		if value != int64(want) {
			return nil, fmt.Errorf("climate_cell_index.i4 cell %d maps to %d, want nearest native cell %d", i, value, want)
		}
		index[i] = int32(value)
	}
	return index, nil
}

func nearestAxis(center float64, axis []float64, circular bool) int {
	best, bestDistance := 0, math.Inf(1)
	for i, value := range axis {
		distance := math.Abs(center - value)
		if circular {
			distance = min(distance, 360-distance)
		}
		if distance < bestDistance {
			best, bestDistance = i, distance
		}
	}
	return best
}

func (in *Inputs) readField(dir string, m manifest, spec fieldSpec) ([]int64, error) {
	field, ok := m.Files[spec.name]
	if !ok {
		return nil, fmt.Errorf("missing input %s", spec.name)
	}
	values, audit, err := readPayload(dir, field, spec)
	if err != nil {
		return nil, err
	}
	in.FieldAudits = append(in.FieldAudits, audit)
	return values, nil
}

func readPayload(dir string, field fieldEntry, spec fieldSpec) ([]int64, FieldAudit, error) {
	if !slices.Equal(field.Shape, spec.shape) || field.Type != spec.dataType || field.Unit != spec.unit {
		return nil, FieldAudit{}, fmt.Errorf("%s: got shape %v type %q unit %q, want %v %q %q",
			spec.name, field.Shape, field.Type, field.Unit, spec.shape, spec.dataType, spec.unit)
	}
	width := 4
	if spec.dataType == "<i8" {
		width = 8
	}
	count := 1
	for _, d := range spec.shape {
		count *= d
	}
	f, err := os.Open(filepath.Join(dir, spec.name))
	if err != nil {
		return nil, FieldAudit{}, err
	}
	defer f.Close()
	size := count * width
	data, err := io.ReadAll(io.LimitReader(f, int64(size)+1))
	if err != nil {
		return nil, FieldAudit{}, fmt.Errorf("read %s: %w", spec.name, err)
	}
	if len(data) != size {
		return nil, FieldAudit{}, fmt.Errorf("%s: wrong byte length, want exactly %d bytes", spec.name, size)
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != field.SHA256 {
		return nil, FieldAudit{}, fmt.Errorf("%s: SHA256 does not match manifest", spec.name)
	}
	audit := FieldAudit{Name: spec.name, SHA256: field.SHA256, Type: field.Type, Unit: field.Unit, Shape: slices.Clone(field.Shape), Min: math.MaxInt64, Max: math.MinInt64}
	values := make([]int64, count)
	for i := range values {
		start := i * width
		var value int64
		if width == 4 {
			value = int64(int32(binary.LittleEndian.Uint32(data[start:])))
		} else {
			value = int64(binary.LittleEndian.Uint64(data[start:]))
		}
		if value < spec.min || value > spec.max {
			return nil, FieldAudit{}, fmt.Errorf("%s sample %d = %d outside [%d,%d] %s", spec.name, i, value, spec.min, spec.max, spec.unit)
		}
		values[i] = value
		audit.Min, audit.Max = min(audit.Min, value), max(audit.Max, value)
	}
	return values, audit, nil
}
