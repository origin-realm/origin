package earth

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/world/earth/model"
)

// Only for a separately born INM V3-B law. These files never drive a live
// monthly pressure or water correction, nor replace data in an A archive.
const (
	v3BBirthManifestFile = "manifest.json"
	v3BINMBirthSHA       = "7af52dcb124ef56eb89f9132161de14e4fb2153d48104476ee22a0de340f0856"
	v3BPressureFile      = "five_ps_dPa.i4"
	v3BVaporFile         = "five_prw_kg.i8"
	// g = 9.80665 m/s²; using source ps in tenths of Pa:
	// total atmospheric mass [kg] = A [m²] × ps [dPa] × 10000 / 980665.
	v3BDryMassDenominator = 980_665
)

type v3BBirthColumn struct {
	VaporKg          int64
	PressureDeciPa   int32
	DryMassWholeKg   int64
	DryMassRemainder int32 // In 1/980665 kg; preserved, never redistributed.
}

func (c v3BBirthColumn) DryMassKg() float64 {
	return float64(c.DryMassWholeKg) + float64(c.DryMassRemainder)/v3BDryMassDenominator
}

func (c v3BBirthColumn) PressurePa() float64 {
	return float64(c.PressureDeciPa) / 10
}

type v3BBirthField struct {
	Shape [2]int `json:"shape"`
	Type  string `json:"dtype"`
	Unit  string `json:"unit"`
	SHA   string `json:"sha256"`
}

type v3BBirthManifest struct {
	Schema       string                   `json:"schema"`
	Experiment   string                   `json:"model"`
	Climatology  string                   `json:"climatology"`
	Calendar     string                   `json:"calendar"`
	FiveAreaSHA  string                   `json:"five_area_sha256"`
	WorldVaporKg int64                    `json:"fine_and_five_integer_kg"`
	Fields       map[string]v3BBirthField `json:"files"`
}

func loadV3BINMBirth(dir string, grid model.Grid) ([]v3BBirthColumn, error) {
	if grid.Rows != 36 || grid.Cols != 72 || len(grid.Cells) != 36*72 {
		return nil, fmt.Errorf("earth V3-B: require the prepared INM five-degree geometry")
	}
	raw, err := os.ReadFile(filepath.Join(dir, v3BBirthManifestFile))
	if err != nil {
		return nil, err
	}
	if v2Digest(raw) != v3BINMBirthSHA {
		return nil, fmt.Errorf("earth V3-B: January ps/prw selection is not the pinned source")
	}
	var m v3BBirthManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m.Schema != "inm-lgm-100y-jan-d0-candidate/v1" ||
		m.Experiment != "INM-CM4-8 lgm r1i1p1f1 Amon gr1 v20190802" ||
		m.Climatology != "model years 1900-1999 Jan mean; D0 Jan 1 00:00" || m.Calendar != "365_day" {
		return nil, fmt.Errorf("earth V3-B: source must be the same locked INM LGM 100-year January climatology")
	}
	areaSHA := sha256.New()
	var word [8]byte
	for i, cell := range grid.Cells {
		if cell.AreaM2 <= 0 || cell.Row != i/grid.Cols || cell.Col != i%grid.Cols {
			return nil, fmt.Errorf("earth V3-B: invalid or transposed geometry cell %d", i)
		}
		binary.LittleEndian.PutUint64(word[:], uint64(cell.AreaM2))
		areaSHA.Write(word[:])
	}
	if hex.EncodeToString(areaSHA.Sum(nil)) != m.FiveAreaSHA {
		return nil, fmt.Errorf("earth V3-B: ps/prw source was prepared for different cell-by-cell areas")
	}
	load := func(name, dtype, unit string, width int) ([]byte, error) {
		field := m.Fields[name]
		if field.Shape != [2]int{grid.Rows, grid.Cols} || field.Type != dtype || field.Unit != unit {
			return nil, fmt.Errorf("earth V3-B: unknown shape, type or unit for %s", name)
		}
		bytes, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if len(bytes) != width*len(grid.Cells) || v2Digest(bytes) != field.SHA {
			return nil, fmt.Errorf("earth V3-B: incompatible or unverified material %s", name)
		}
		return bytes, nil
	}
	pressure, err := load(v3BPressureFile, "<i4", "0.1 Pa", 4)
	if err != nil {
		return nil, err
	}
	vapor, err := load(v3BVaporFile, "<i8", "kg/cell", 8)
	if err != nil {
		return nil, err
	}
	out := make([]v3BBirthColumn, len(grid.Cells))
	var sum, value big.Int
	for i, c := range grid.Cells {
		out[i], err = deriveV3BBirthColumn(c.AreaM2, int32(binary.LittleEndian.Uint32(pressure[4*i:])), int64(binary.LittleEndian.Uint64(vapor[8*i:])))
		if err != nil {
			return nil, fmt.Errorf("earth V3-B: cell %d: %w", i, err)
		}
		sum.Add(&sum, value.SetInt64(out[i].VaporKg))
	}
	if sum.Cmp(value.SetInt64(m.WorldVaporKg)) != 0 {
		return nil, fmt.Errorf("earth V3-B: opening vapor does not match the exact published source total")
	}
	return out, nil
}

func deriveV3BBirthColumn(area int64, pressureDeciPa int32, vaporKg int64) (v3BBirthColumn, error) {
	if area <= 0 || pressureDeciPa <= 0 || vaporKg < 0 {
		return v3BBirthColumn{}, fmt.Errorf("invalid area, pressure or vapor")
	}
	var numerator, value, whole, rem big.Int
	numerator.SetInt64(area).Mul(&numerator, value.SetInt64(10_000*int64(pressureDeciPa)))
	numerator.Sub(&numerator, new(big.Int).Mul(value.SetInt64(vaporKg), big.NewInt(v3BDryMassDenominator)))
	if numerator.Sign() <= 0 {
		return v3BBirthColumn{}, fmt.Errorf("opening vapor leaves no physically positive dry column")
	}
	whole.QuoRem(&numerator, big.NewInt(v3BDryMassDenominator), &rem)
	if !whole.IsInt64() {
		return v3BBirthColumn{}, fmt.Errorf("dry atmospheric mass is not representable")
	}
	return v3BBirthColumn{VaporKg: vaporKg, PressureDeciPa: pressureDeciPa, DryMassWholeKg: whole.Int64(), DryMassRemainder: int32(rem.Int64())}, nil
}
