package dyn

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

// TerrainDiagnosticPoint is a stored value and its zero-based grid indices.
// I increases east from longitude 0, J increases north from the South Pole,
// and K increases upward from the bottom layer. A surface point has K = -1.
// The value's exact position within the indexed cell depends on its field.
type TerrainDiagnosticPoint struct {
	I, J, K int
	Value   float64
}

// TerrainDiagnosticRange locates the smallest and largest signed values.
type TerrainDiagnosticRange struct {
	Min, Max TerrainDiagnosticPoint
}

// TerrainLayerDiagnostics summarizes one layer in a terrain snapshot. Wind
// peaks retain the sign of the largest absolute component. They are reported
// separately on the west (U) and south (V) faces, not as a wind speed.
type TerrainLayerDiagnostics struct {
	ThicknessPa     TerrainDiagnosticRange
	PeakUMetersPerS TerrainDiagnosticPoint
	PeakVMetersPerS TerrainDiagnosticPoint
	PeakWPaPerS     TerrainDiagnosticPoint // Pressure motion at the lower interface, positive downward.
	DryStockKG      int64                  // Sum of the serialized integer stocks in this layer.
}

// TerrainDiagnosticFrame summarizes the initial state or a completed step.
// ElapsedSeconds is calculated from the caller's options, not read from disk.
type TerrainDiagnosticFrame struct {
	Step           int
	ElapsedSeconds int
	SurfacePa      TerrainDiagnosticRange
	Layers         []TerrainLayerDiagnostics // Bottom layer first.
}

// ReadTerrainDiagnostics summarizes the raw little-endian stream written by
// RunTerrainShort, from t=0 through the final step. Pass the options used to
// write it. For the terrain command's output, give it a decompressed reader.
//
// All stored floating-point values must be finite, thicknesses positive, and
// integer stocks nonnegative. Layer stock totals must fit in an int64. Ties
// select the first stored location (lowest J, then I). On any read, validation,
// or length error, no frames are returned. The reader must end after the
// expected last frame.
//
// The stream is headerless. A structural match does not prove the case,
// terrain input, timestep, provenance, or physical validity of the snapshots.
func ReadTerrainDiagnostics(input io.Reader, options TerrainShortOptions) ([]TerrainDiagnosticFrame, error) {
	if input == nil {
		return nil, fmt.Errorf("terrain diagnostics: nil input")
	}
	switch options.Case {
	case "old", "zero", "mountain", "real":
	default:
		return nil, fmt.Errorf("terrain diagnostics: unknown case %q", options.Case)
	}
	if (options.GridDegrees != 5 && options.GridDegrees != 2.5) || (options.StepSeconds != 450 && options.StepSeconds != 900) {
		return nil, fmt.Errorf("terrain diagnostics: use a 5°/2.5° grid and 900/450 s steps")
	}
	if options.DurationSeconds <= 0 || options.DurationSeconds > 3600 || options.DurationSeconds%options.StepSeconds != 0 {
		return nil, fmt.Errorf("terrain diagnostics: duration must be a whole number of steps in (0, 3600] s")
	}

	spec := terrainSpec(options.GridDegrees, float64(options.StepSeconds))
	reader := bufio.NewReaderSize(input, terrainDiagnosticBufferSize)
	frames := make([]TerrainDiagnosticFrame, 1+options.DurationSeconds/options.StepSeconds)
	for step := range frames {
		frame := &frames[step]
		frame.Step = step
		frame.ElapsedSeconds = step * options.StepSeconds
		frame.Layers = make([]TerrainLayerDiagnostics, spec.levels())
		for _, field := range terrainDiagnosticFields {
			if !field.layered {
				if err := readTerrainDiagnosticPlane(reader, spec, field, -1, frame); err != nil {
					return nil, err
				}
				continue
			}
			for layer := range frame.Layers {
				if err := readTerrainDiagnosticPlane(reader, spec, field, layer, frame); err != nil {
					return nil, err
				}
			}
		}
	}
	switch _, err := reader.ReadByte(); err {
	case io.EOF:
		return frames, nil
	case nil:
		return nil, fmt.Errorf("terrain diagnostics: trailing data after frame %d", len(frames)-1)
	default:
		return nil, fmt.Errorf("terrain diagnostics: check end of stream: %w", err)
	}
}

const terrainDiagnosticBufferSize = 32 * 1024

type terrainDiagnosticKind uint8

const (
	terrainCheckFinite terrainDiagnosticKind = iota
	terrainReadSurface
	terrainReadU
	terrainReadV
	terrainReadW
	terrainReadThickness
	terrainReadStock
)

type terrainDiagnosticField struct {
	name    string
	layered bool
	kind    terrainDiagnosticKind
}

// This is the field order of caseHS94.writeTerrainState. W, like U and V,
// occupies a full set of layers, with no additional plane at the top.
var terrainDiagnosticFields = [...]terrainDiagnosticField{
	{"height", false, terrainCheckFinite},
	{"ground geopotential", false, terrainCheckFinite},
	{"surface pressure", false, terrainReadSurface},
	{"surface pressure increment", false, terrainCheckFinite},
	{"area", false, terrainCheckFinite},
	{"U", true, terrainReadU},
	{"V", true, terrainReadV},
	{"W", true, terrainReadW},
	{"potential temperature", true, terrainCheckFinite},
	{"model geopotential", true, terrainCheckFinite},
	{"physical geopotential", true, terrainCheckFinite},
	{"pressure thickness", true, terrainReadThickness},
	{"X transport", true, terrainCheckFinite},
	{"Y transport", true, terrainCheckFinite},
	{"dry stock", true, terrainReadStock},
}

func readTerrainDiagnosticPlane(reader *bufio.Reader, spec caseSpec, field terrainDiagnosticField, k int, frame *TerrainDiagnosticFrame) error {
	const wordBytes = 8
	cells := spec.cells()
	for start := 0; start < cells; {
		count := min(cells-start, terrainDiagnosticBufferSize/wordBytes)
		block, err := reader.Peek(count * wordBytes)
		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return fmt.Errorf("terrain diagnostics: frame %d %s k=%d: %w", frame.Step, field.name, k, err)
		}
		for offset := range count {
			cell := start + offset
			word := binary.LittleEndian.Uint64(block[offset*wordBytes:])
			i, j := cell%spec.nx, cell/spec.nx
			if field.kind == terrainReadStock {
				stock := int64(word)
				total := &frame.Layers[k].DryStockKG
				if stock < 0 || stock > math.MaxInt64-*total {
					return fmt.Errorf("terrain diagnostics: frame %d invalid dry stock or layer total overflow at i=%d j=%d k=%d: %d", frame.Step, i, j, k, stock)
				}
				*total += stock
				continue
			}

			value := math.Float64frombits(word)
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return fmt.Errorf("terrain diagnostics: frame %d non-finite %s at i=%d j=%d k=%d", frame.Step, field.name, i, j, k)
			}
			point := TerrainDiagnosticPoint{I: i, J: j, K: k, Value: value}
			switch field.kind {
			case terrainReadSurface:
				updateTerrainDiagnosticRange(&frame.SurfacePa, point, cell == 0)
			case terrainReadU:
				updateTerrainDiagnosticPeak(&frame.Layers[k].PeakUMetersPerS, point, cell == 0)
			case terrainReadV:
				updateTerrainDiagnosticPeak(&frame.Layers[k].PeakVMetersPerS, point, cell == 0)
			case terrainReadW:
				updateTerrainDiagnosticPeak(&frame.Layers[k].PeakWPaPerS, point, cell == 0)
			case terrainReadThickness:
				if value <= 0 {
					return fmt.Errorf("terrain diagnostics: frame %d nonpositive pressure thickness at i=%d j=%d k=%d: %g Pa", frame.Step, i, j, k, value)
				}
				updateTerrainDiagnosticRange(&frame.Layers[k].ThicknessPa, point, cell == 0)
			}
		}
		// Peek already made these bytes available, so Discard cannot short-read.
		_, _ = reader.Discard(count * wordBytes)
		start += count
	}
	return nil
}

func updateTerrainDiagnosticRange(result *TerrainDiagnosticRange, point TerrainDiagnosticPoint, first bool) {
	if first || point.Value < result.Min.Value {
		result.Min = point
	}
	if first || point.Value > result.Max.Value {
		result.Max = point
	}
}

func updateTerrainDiagnosticPeak(result *TerrainDiagnosticPoint, point TerrainDiagnosticPoint, first bool) {
	if first || math.Abs(point.Value) > math.Abs(result.Value) {
		*result = point
	}
}
