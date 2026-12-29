package ocean

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

// SeaSurfaceMM is the change in local freshwater-equivalent column height
// since initialization. It uses the fixed ocean area (including beneath any
// fixed non-land ice) and 1000 kg/m³; it is
// not observed sea level or an ocean circulation or redistribution model.
// Floating ice is included by mass so freeze/melt alone cannot change the
// diagnostic. It rounds to the nearest mm, with halves away from zero.
func SeaSurfaceMM(cell model.Cell, liquidKg, iceKg, initialLiquidKg, initialIceKg int64) (int64, error) {
	if cell.LandPPM < 0 || cell.LandPPM > wholePPM {
		return 0, fmt.Errorf("sea surface: land fraction %d is outside [0,%d] ppm", cell.LandPPM, wholePPM)
	}
	if !cell.JointKnown && cell.LandPPM == wholePPM {
		return 0, nil
	}
	// The model's fixed Earth grids are below this bound; it also keeps the
	// legacy fallback's area × fraction multiplication within int64.
	if cell.AreaM2 <= 0 || cell.AreaM2 > 1<<39 {
		return 0, fmt.Errorf("sea surface: invalid world cell area %d m²", cell.AreaM2)
	}
	seaArea := cell.OceanAreaM2()
	if seaArea == 0 {
		return 0, nil
	}
	if seaArea < 0 || seaArea > cell.AreaM2 || liquidKg < 0 || iceKg < 0 || initialLiquidKg < 0 || initialIceKg < 0 {
		return 0, fmt.Errorf("sea surface: require valid ocean area and nonnegative water masses")
	}

	current := uint64(liquidKg) + uint64(iceKg)
	initial := uint64(initialLiquidKg) + uint64(initialIceKg)
	negative := current < initial
	difference := max(current, initial) - min(current, initial)

	// 1 mm at 1000 kg/m³ is 1 kg per ocean m².
	area := uint64(seaArea)
	height, remainder := difference/area, difference%area
	roundUp := remainder >= area/2+area%2
	limit := uint64(math.MaxInt64)
	if negative {
		limit++
	}
	if height > limit || (height == limit && roundUp) {
		return 0, fmt.Errorf("sea surface: height change exceeds supported integer range")
	}
	if roundUp {
		height++
	}
	if negative {
		if height == uint64(math.MaxInt64)+1 {
			return math.MinInt64, nil
		}
		return -int64(height), nil
	}
	return int64(height), nil
}

type runoffRow struct {
	row       int
	nearestAt []int
}

// setRunoffDestinations sets the routing assumption: land runoff goes to the
// geometrically nearest grid cell with a nonzero sea fraction. On a mixed
// cell the sea portion of that same cell receives it. This is not a watershed,
// river network, current or observed path. The clock moves the mass.
func setRunoffDestinations(grid *model.Grid) error {
	rows, cols := grid.Rows, grid.Cols
	seaRows := make([]runoffRow, 0, rows)
	for row := 0; row < rows; row++ {
		first := row * cols
		var wetColumns []int
		for col := 0; col < cols; col++ {
			id := first + col
			if grid.Cells[id].OceanAreaM2() > 0 {
				wetColumns = append(wetColumns, col)
				grid.Cells[id].RunoffTo = id
			} else {
				grid.Cells[id].RunoffTo = -1
			}
		}
		if len(wetColumns) > 0 {
			seaRows = append(seaRows, runoffRow{row: row, nearestAt: nearestSeaColumns(cols, wetColumns)})
		}
	}
	if len(seaRows) == 0 {
		return fmt.Errorf("runoff routing: no cell has a sea fraction")
	}

	// For a fixed destination latitude, maximizing the spherical dot product
	// chooses the wet column closest in longitude. Search only that column in
	// each row rather than comparing every wet cell with every dry cell.
	sinLat, cosLat := make([]float64, rows), make([]float64, rows)
	for row := range sinLat {
		center := -math.Pi/2 + (float64(row)+0.5)*math.Pi/float64(rows)
		sinLat[row], cosLat[row] = math.Sincos(center)
	}
	cosLonDelta := make([]float64, cols/2+1)
	for delta := range cosLonDelta {
		cosLonDelta[delta] = math.Cos(2 * math.Pi * float64(delta) / float64(cols))
	}
	const sameDistanceTolerance = 1e-15 // Roundoff in equivalent spherical dot products.
	for id := range grid.Cells {
		cell := &grid.Cells[id]
		if cell.RunoffTo >= 0 {
			continue
		}
		bestScore := math.Inf(-1)
		for _, candidate := range seaRows {
			col := candidate.nearestAt[cell.Col]
			delta := max(col, cell.Col) - min(col, cell.Col)
			score := sinLat[cell.Row]*sinLat[candidate.row] +
				cosLat[cell.Row]*cosLat[candidate.row]*cosLonDelta[min(delta, cols-delta)]
			// Ascending row order plus the column tie break keeps the
			// lowest grid index when two distances are equal.
			if score > bestScore+sameDistanceTolerance {
				bestScore = score
				cell.RunoffTo = candidate.row*cols + col
			}
		}
	}
	return nil
}

func nearestSeaColumns(cols int, wetColumns []int) []int {
	nearest := make([]int, cols)
	eastIndex := 0
	for col := range nearest {
		for eastIndex < len(wetColumns) && wetColumns[eastIndex] < col {
			eastIndex++
		}
		east := wetColumns[eastIndex%len(wetColumns)]
		west := wetColumns[(eastIndex+len(wetColumns)-1)%len(wetColumns)]
		eastSteps := (east - col + cols) % cols
		westSteps := (col - west + cols) % cols
		switch {
		case eastSteps < westSteps:
			nearest[col] = east
		case westSteps < eastSteps:
			nearest[col] = west
		default:
			nearest[col] = min(east, west)
		}
	}
	return nearest
}
