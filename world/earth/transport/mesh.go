package transport

import (
	"fmt"
	"math"
	"sort"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	earthRadiusM       = 6_371_000.0
	gravityMPerS2      = 9.80665
	seaLevelPressurePa = 101_325.0
	pressureScaleM     = 8_400.0
)

// BuildMesh builds one whole-sphere finite-volume air mesh. In the absence
// of supplied pressure it uses the existing local heat model's hydrostatic
// column proxy, not a reconstructed surface-pressure observation.
func BuildMesh(grid model.Grid) (model.AirMesh, error) {
	return buildMesh(grid, nil)
}

// BuildMeshWithPressure uses explicitly supplied positive surface pressures
// in Pa. These are not sea-level pressures; altitude must not be applied a
// second time. The caller remains responsible for source identity and date.
func BuildMeshWithPressure(grid model.Grid, pressurePa []int32) (model.AirMesh, error) {
	if len(pressurePa) != len(grid.Cells) {
		return model.AirMesh{}, fmt.Errorf("transport mesh: need one surface pressure per cell")
	}
	return buildMesh(grid, pressurePa)
}

func buildMesh(grid model.Grid, pressurePa []int32) (model.AirMesh, error) {
	if grid.Rows < 2 || grid.Cols < 3 || grid.Rows > math.MaxInt/grid.Cols ||
		len(grid.Cells) != grid.Rows*grid.Cols {
		return model.AirMesh{}, fmt.Errorf("transport mesh: invalid full-sphere rectangular grid")
	}
	mesh := model.AirMesh{
		Rows: grid.Rows, Cols: grid.Cols,
		Cells: make([]model.AirColumnGeometry, len(grid.Cells)),
		Faces: make([]model.AirFaceGeometry, 0, grid.Cols*(2*grid.Rows-1)),
	}
	columnMassPerM2 := make([]float64, len(grid.Cells))
	for index, cell := range grid.Cells {
		if err := validateCell(cell, grid.Rows, grid.Cols, index); err != nil {
			return model.AirMesh{}, err
		}
		height := math.Max(0, float64(cell.LandElevationDM)/10)
		meanHeight := height * float64(cell.LandAreaM2()) / float64(cell.AreaM2)
		pressure := seaLevelPressurePa * math.Exp(-meanHeight/pressureScaleM)
		if pressurePa != nil {
			if pressurePa[index] <= 0 {
				return model.AirMesh{}, fmt.Errorf("transport mesh: nonpositive surface pressure at cell %d", index)
			}
			pressure = float64(pressurePa[index])
		}
		columnMassPerM2[index] = pressure / gravityMPerS2
		mass := columnMassPerM2[index] * float64(cell.AreaM2)
		if mass <= 0 || math.IsInf(mass, 0) || math.IsNaN(mass) {
			return model.AirMesh{}, fmt.Errorf("transport mesh: unrepresentable air mass at cell %d", index)
		}
		mesh.Cells[index] = model.AirColumnGeometry{
			MassKg: mass, AltitudeM: meanHeight, AreaM2: cell.AreaM2,
		}
	}

	latitudeStep := math.Pi / float64(grid.Rows)
	longitudeStep := 2 * math.Pi / float64(grid.Cols)
	for row := 0; row < grid.Rows; row++ {
		latitude := -math.Pi/2 + (float64(row)+0.5)*latitudeStep
		// The meridional face has angular length Δφ. The centers are on
		// the same parallel; their shortest spherical separation is used.
		eastWestFaceLength := earthRadiusM * latitudeStep
		eastWestDistance := 2 * earthRadiusM * math.Asin(math.Cos(latitude)*math.Sin(longitudeStep/2))
		for col := 0; col < grid.Cols; col++ {
			index := row*grid.Cols + col
			east := row*grid.Cols + (col+1)%grid.Cols
			mesh.Faces = append(mesh.Faces, face(index, east, true, eastWestFaceLength/eastWestDistance, columnMassPerM2))
			if row+1 == grid.Rows {
				continue // No edge crosses either pole.
			}
			north := index + grid.Cols
			boundaryLatitude := -math.Pi/2 + float64(row+1)*latitudeStep
			northSouthFaceLength := earthRadiusM * math.Cos(boundaryLatitude) * longitudeStep
			northSouthDistance := earthRadiusM * latitudeStep
			mesh.Faces = append(mesh.Faces, face(index, north, false, northSouthFaceLength/northSouthDistance, columnMassPerM2))
		}
	}
	// A face is an undirected physical connection; its eventual signed
	// transfer always uses this stable lower-index-to-higher-index direction.
	sort.Slice(mesh.Faces, func(left, right int) bool {
		a, b := mesh.Faces[left], mesh.Faces[right]
		if a.From != b.From {
			return a.From < b.From
		}
		return a.To < b.To
	})
	return mesh, nil
}

func face(left, right int, eastWest bool, lengthOverDistance float64, columnMassPerM2 []float64) model.AirFaceGeometry {
	if left > right {
		left, right = right, left
	}
	return model.AirFaceGeometry{
		From: left, To: right, EastWest: eastWest,
		FactorKgPerM2: (columnMassPerM2[left] + columnMassPerM2[right]) / 2 * lengthOverDistance,
	}
}

func validateCell(cell model.Cell, rows, cols, index int) error {
	row, col := index/cols, index%cols
	expectedLatitude := int32(math.Round(-90_000 + (float64(row)+0.5)*180_000/float64(rows)))
	if cell.Row != row || cell.Col != col || cell.GridRows != rows ||
		cell.LatitudeMilliDeg != expectedLatitude || cell.AreaM2 <= 0 || cell.AreaM2 > 1<<39 ||
		cell.LandPPM < 0 || cell.LandPPM > model.PartsPerMillion ||
		cell.IcePPM < 0 || cell.IcePPM > model.PartsPerMillion {
		return fmt.Errorf("transport mesh: invalid geometry at cell %d", index)
	}
	if !cell.JointKnown {
		return nil
	}
	// Subtract rather than add untrusted areas so invalid inputs cannot
	// overflow before the equality check.
	remaining := cell.AreaM2
	for _, area := range [...]int64{cell.LandIceM2, cell.LandNoIceM2, cell.NonLandIceM2, cell.OpenSeaM2} {
		if area < 0 || area > remaining {
			return fmt.Errorf("transport mesh: invalid joint areas at cell %d", index)
		}
		remaining -= area
	}
	if remaining != 0 {
		return fmt.Errorf("transport mesh: incomplete joint areas at cell %d", index)
	}
	return nil
}
