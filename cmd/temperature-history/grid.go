package main

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"slices"
	"strconv"

	"github.com/origin-realm/origin/world/earth/grid"
	"github.com/origin-realm/origin/world/earth/model"
)

const bandCount = 36

func measure(e *evidence, areasPath, referencePath, aPath, bPath string) error {
	areas, areaHash, err := readCells(areasPath, "area_m2", 63, func(row, col int, area int64) grid.CellArea {
		return grid.CellArea{Row: row, Col: col, AreaM2: area}
	})
	if err != nil {
		return err
	}
	reference, referenceHash, err := readTemperatures(referencePath)
	if err != nil {
		return err
	}
	a, err := measureCandidate(e, areas, reference, aPath)
	if err != nil {
		return err
	}
	b, err := measureCandidate(e, areas, reference, bPath)
	if err != nil {
		return err
	}

	e.AreasSHA256, e.ReferenceSHA256 = areaHash, referenceHash
	e.A.SHA256, e.B.SHA256 = a.sha256, b.sha256
	e.Bands = make([]band, bandCount)
	for i, box := range a.bands {
		other := b.bands[i]
		if box.SouthMilliDeg != other.SouthMilliDeg || box.NorthMilliDeg != other.NorthMilliDeg || box.AreaM2 != other.AreaM2 {
			return fmt.Errorf("SDK reported different boundaries or areas for the same grid at band %d", i+1)
		}
		e.Bands[i] = band{
			South: box.SouthMilliDeg, North: box.NorthMilliDeg, AreaM2: box.AreaM2,
			ASum: a.sums[i].String(), BSum: b.sums[i].String(),
		}
	}
	return nil
}

type measurements struct {
	sha256 string
	bands  []model.Band
	sums   [bandCount]big.Int
}

func measureCandidate(e *evidence, areas []grid.CellArea, reference []grid.CellTemperature, path string) (measurements, error) {
	var result measurements
	layout, err := grid.NewIndexedBands(e.Rows, e.Cols, areas)
	if err != nil {
		return result, fmt.Errorf("area grid: %w", err)
	}
	simulated, digest, err := readTemperatures(path)
	if err != nil {
		return result, err
	}
	if err := layout.Add(e.Month-1, simulated, reference); err != nil {
		return result, fmt.Errorf("compare %s with reference: %w", path, err)
	}
	for _, box := range layout.Report() {
		if box.Month == e.Month {
			result.bands = append(result.bands, box)
		}
	}
	if len(result.bands) != bandCount {
		return result, fmt.Errorf("SDK returned %d bands for month %d, want %d", len(result.bands), e.Month, bandCount)
	}

	// The SDK has already checked complete coordinates and bounds. The
	// public report supplies band areas but not the exact MAE numerator.
	areaAt := make([]int64, len(areas))
	for _, cell := range areas {
		areaAt[cell.Row*e.Cols+cell.Col] = cell.AreaM2
	}
	referenceAt := make([]int32, len(reference))
	for _, cell := range reference {
		referenceAt[cell.Row*e.Cols+cell.Col] = cell.TemperatureMK
	}
	rowsPerBand := e.Rows / bandCount
	var term, weight big.Int
	for _, cell := range simulated {
		index := cell.Row*e.Cols + cell.Col
		difference := int64(cell.TemperatureMK) - int64(referenceAt[index])
		term.SetInt64(max(difference, -difference))
		term.Mul(&term, weight.SetInt64(areaAt[index]))
		sum := &result.sums[cell.Row/rowsPerBand]
		sum.Add(sum, &term)
	}
	result.sha256 = digest
	return result, nil
}

func readTemperatures(path string) ([]grid.CellTemperature, string, error) {
	return readCells(path, "temperature_mk", 31, func(row, col int, mk int64) grid.CellTemperature {
		return grid.CellTemperature{Row: row, Col: col, TemperatureMK: int32(mk)}
	})
}

func readCells[T any](path, valueName string, valueBits int, makeCell func(int, int, int64) T) (cells []T, digest string, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close %s: %w", path, closeErr))
		}
	}()

	hash := sha256.New()
	reader := csv.NewReader(io.TeeReader(file, hash))
	expected := []string{"row", "col", valueName}
	reader.FieldsPerRecord = len(expected)
	header, err := reader.Read()
	if err != nil {
		return nil, "", fmt.Errorf("%s: read CSV header (expected row,col,%s): %w", path, valueName, err)
	}
	if !slices.Equal(header, expected) {
		return nil, "", fmt.Errorf("%s: expected header %v, got %v", path, expected, header)
	}
	bits := [...]int{strconv.IntSize - 1, strconv.IntSize - 1, valueBits}
	for {
		row, err := reader.Read()
		if err == io.EOF {
			return cells, hex.EncodeToString(hash.Sum(nil)), nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("%s: read CSV: %w", path, err)
		}
		var values [3]uint64
		for i, text := range row {
			value, err := strconv.ParseUint(text, 10, bits[i])
			if err != nil {
				line, column := reader.FieldPos(i)
				return nil, "", fmt.Errorf("%s:%d:%d: invalid %s: %w", path, line, column, expected[i], err)
			}
			values[i] = value
		}
		cells = append(cells, makeCell(int(values[0]), int(values[1]), int64(values[2])))
	}
}
