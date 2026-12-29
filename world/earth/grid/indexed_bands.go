package grid

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

// CellArea declares a cell's positive area in square metres.
// Row and Col are zero-based, from south to north and eastward from 0°.
type CellArea struct {
	Row, Col int
	AreaM2   int64
}

// CellTemperature gives a cell's absolute temperature in millikelvin.
// Row and Col use the same coordinates as CellArea.
type CellTemperature struct {
	Row, Col      int
	TemperatureMK int32
}

// IndexedBands aligns externally supplied temperatures by cell coordinates
// before comparing them with the area and time weights used by Bands.
// Construct one with NewIndexedBands.
type IndexedBands struct {
	bands                *Bands
	rows                 int
	simulated, reference []int32
}

// A band can receive 365 samples per cell each year. Its largest possible
// squared error per cell and day is MaxInt32² (MaxInt32 mK vs 0 mK).
// Cap the area so their product fits Bands' signed 128-bit accumulator.
const maxIndexedBandAreaM2 = int64(((1 << 127) - 1) / (365 * math.MaxInt32 * math.MaxInt32))

// NewIndexedBands declares the complete area table of a global grid. Rows must
// divide evenly among 36 five-degree latitude bands, and columns must be
// positive. The order of areas is arbitrary. Each band's total area is limited
// to 101,078,049,813,092,716 square metres to keep the annual error sums exact.
func NewIndexedBands(rows, cols int, areas []CellArea) (*IndexedBands, error) {
	if rows <= 0 || rows%bandCount != 0 || cols <= 0 {
		return nil, fmt.Errorf("indexed bands: grid shape %dx%d requires positive dimensions and rows divisible by %d", rows, cols, bandCount)
	}
	// Check cardinality before allocating, without multiplying untrusted dimensions.
	if len(areas)%cols != 0 || len(areas)/cols != rows {
		return nil, fmt.Errorf("areas: got %d entries; grid %dx%d requires one per cell", len(areas), rows, cols)
	}
	layout := model.Grid{Rows: rows, Cols: cols, Cells: make([]model.Cell, len(areas))}
	for _, cell := range areas {
		if cell.Row < 0 || cell.Row >= rows || cell.Col < 0 || cell.Col >= cols {
			return nil, fmt.Errorf("areas: cell (%d, %d) is outside grid %dx%d", cell.Row, cell.Col, rows, cols)
		}
		index := cell.Row*cols + cell.Col
		if layout.Cells[index].AreaM2 != 0 {
			return nil, fmt.Errorf("areas: duplicate cell (%d, %d)", cell.Row, cell.Col)
		}
		if cell.AreaM2 <= 0 {
			return nil, fmt.Errorf("areas: cell (%d, %d) must have a positive area", cell.Row, cell.Col)
		}
		layout.Cells[index] = model.Cell{Row: cell.Row, Col: cell.Col, GridRows: rows, AreaM2: cell.AreaM2}
	}
	bands, err := NewBands(layout)
	if err != nil {
		return nil, fmt.Errorf("areas: %w", err)
	}
	for index, span := range bands.spans {
		if span.area > maxIndexedBandAreaM2 {
			return nil, fmt.Errorf("areas: latitude band %d has %d m²; maximum is %d m²", index, span.area, maxIndexedBandAreaM2)
		}
	}
	return &IndexedBands{bands: bands, rows: rows}, nil
}

// Add records one day's temperatures in a zero-based month, as in Bands.Add.
// Each table may be in any order but must contain every cell exactly once.
// Temperatures must be nonnegative; negative missing-value sentinels are rejected.
// An invalid table or date does not add a day to the report.
func (b *IndexedBands) Add(month int, simulated, reference []CellTemperature) error {
	size := len(b.bands.area)
	if len(simulated) != size {
		return fmt.Errorf("simulated temperatures: got %d entries; want %d", len(simulated), size)
	}
	if len(reference) != size {
		return fmt.Errorf("reference temperatures: got %d entries; want %d", len(reference), size)
	}
	if b.simulated == nil {
		b.simulated = make([]int32, size)
		b.reference = make([]int32, size)
	}
	if err := b.align("simulated temperatures", simulated, b.simulated); err != nil {
		return err
	}
	if err := b.align("reference temperatures", reference, b.reference); err != nil {
		return err
	}
	return b.bands.Add(month, b.simulated, b.reference)
}

func (b *IndexedBands) align(table string, samples []CellTemperature, aligned []int32) error {
	const unset = -1
	for index := range aligned {
		aligned[index] = unset
	}
	cols := b.bands.cols
	for _, cell := range samples {
		if cell.Row < 0 || cell.Row >= b.rows || cell.Col < 0 || cell.Col >= cols {
			return fmt.Errorf("%s: cell (%d, %d) is outside grid %dx%d", table, cell.Row, cell.Col, b.rows, cols)
		}
		index := cell.Row*cols + cell.Col
		if aligned[index] != unset {
			return fmt.Errorf("%s: duplicate cell (%d, %d)", table, cell.Row, cell.Col)
		}
		if cell.TemperatureMK < 0 {
			return fmt.Errorf("%s: cell (%d, %d) has negative absolute temperature %d mK", table, cell.Row, cell.Col, cell.TemperatureMK)
		}
		aligned[index] = cell.TemperatureMK
	}
	return nil
}

// Report returns the monthly and annual summaries provided by Bands.Report.
func (b *IndexedBands) Report() []model.Band {
	return b.bands.Report()
}
