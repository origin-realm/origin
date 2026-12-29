// Package climatefixture writes synthetic data for exercising the pack reader.
// The generated values are test fixtures, not climate data.
package climatefixture

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

type field struct {
	Shape  []int  `json:"shape"`
	Type   string `json:"dtype"`
	Unit   string `json:"unit"`
	SHA256 string `json:"sha256"`
}

type climateGrid struct {
	Latitude  []float64 `json:"latitude"`
	Longitude []float64 `json:"longitude"`
}

// Write creates a base pack in a new directory and writes its manifest last.
// Pass fine for the 0.5-degree grid; otherwise it produces the 5-degree grid.
func Write(dir string, fine bool) error {
	if err := os.Mkdir(dir, 0755); err != nil {
		return fmt.Errorf("create new climate fixture directory: %w", err)
	}

	rows, cols := 36, 72
	climateRows, climateCols := rows, cols
	if fine {
		rows, cols = 360, 720
		climateRows, climateCols = 120, 180
	}
	manifest := struct {
		Order       string           `json:"order"`
		Files       map[string]field `json:"files"`
		ClimateGrid *climateGrid     `json:"climate_grid,omitempty"`
	}{
		Order: "Latitude south to north, longitude eastward from 0 degrees",
		Files: make(map[string]field),
	}
	write := func(name, dtype, unit string, shape []int, data []byte) error {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
			return err
		}
		manifest.Files[name] = field{shape, dtype, unit, fmt.Sprintf("%x", sha256.Sum256(data))}
		return nil
	}
	writeI4 := func(name, unit string, shape []int, count int, value func(int) int32) error {
		data := make([]byte, 4*count)
		for i := range count {
			binary.LittleEndian.PutUint32(data[4*i:], uint32(value(i)))
		}
		return write(name, "<i4", unit, shape, data)
	}

	cellShape := []int{rows, cols}
	areaShape, areasPerRow := cellShape, cols
	if fine {
		areaShape, areasPerRow = []int{rows}, 1
	}
	area := make([]byte, 8*rows*areasPerRow)
	for row := range rows {
		areaM2 := fineArea(row)
		if !fine {
			areaM2 = 0
			for band := 10 * row; band < 10*(row+1); band++ {
				areaM2 += 10 * fineArea(band)
			}
		}
		for col := range areasPerRow {
			binary.LittleEndian.PutUint64(area[8*(row*areasPerRow+col):], uint64(areaM2))
		}
	}
	if err := write("cell_area_m2.i8", "<i8", "m2", areaShape, area); err != nil {
		return err
	}

	type sampleField struct {
		name, unit string
		value      int32
	}
	staticFields := []sampleField{
		{"elevation_dm.i4", "dm", -70}, {"land_ppm.i4", "ppm", 250_000}, {"ice_ppm.i4", "ppm", 100_000},
	}
	if !fine {
		staticFields = append(staticFields, sampleField{"land_elevation_dm.i4", "dm", 50})
	}
	for _, f := range staticFields {
		if err := writeI4(f.name, f.unit, cellShape, rows*cols, func(i int) int32 {
			if i == 0 {
				return f.value
			}
			return 0
		}); err != nil {
			return err
		}
	}

	if fine {
		axes := &climateGrid{Latitude: make([]float64, climateRows), Longitude: make([]float64, climateCols)}
		for i := range axes.Latitude {
			axes.Latitude[i] = -89.25 + 1.5*float64(i)
		}
		for i := range axes.Longitude {
			axes.Longitude[i] = 2 * float64(i)
		}
		manifest.ClimateGrid = axes
		if err := writeI4("climate_cell_index.i4", "index", cellShape, rows*cols, func(i int) int32 {
			row, col := i/cols, i%cols
			// Three fine rows fit each native latitude band. The longitude
			// axis starts at 0 degrees and the closest cell wraps at 360.
			return int32(row/3*climateCols + (col+2)/4%climateCols)
		}); err != nil {
			return err
		}
	}

	monthlyFields := []sampleField{
		{"monthly_tas.i4", "mK", 270_000},
		{"monthly_pr.i4", "kg m-2 s-1 *1e9", 300},
		{"monthly_prsn.i4", "kg m-2 s-1 *1e9", 310},
		{"monthly_evspsbl.i4", "kg m-2 s-1 *1e9", -20},
		{"monthly_rsds.i4", "mW m-2", 120_000},
		{"monthly_sfcWind.i4", "mm s-1", 3_500},
		{"monthly_huss.i4", "kg/kg *1e7", 20_000},
	}
	sourceCells := climateRows * climateCols
	monthlyShape := []int{12, climateRows, climateCols}
	for _, f := range monthlyFields {
		if err := writeI4(f.name, f.unit, monthlyShape, 12*sourceCells, func(i int) int32 {
			if f.name == "monthly_tas.i4" {
				// Distinguish month and native column without simulating temperature.
				return f.value + int32(100*(i/sourceCells)+i%climateCols)
			}
			return f.value
		}); err != nil {
			return err
		}
	}

	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), append(data, '\n'), 0644)
}

func fineArea(row int) int64 {
	const radiusM, rows, cols = 6_371_000, 360, 720
	step := math.Pi / rows
	low := -math.Pi/2 + float64(row)*step
	return int64(math.Round(radiusM * radiusM * (2 * math.Pi / cols) * (math.Sin(low+step) - math.Sin(low))))
}
