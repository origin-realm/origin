package sf3

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

//go:embed data/SolarModels_ICE2023_v1.2.zip
var archive []byte

// Never run the upstream notebooks or extract to disk. Read only these
// three data members from the original, checksum-tested Zenodo archive.
func members() (string, string, string, error) {
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return "", "", "", err
	}
	var files [3]string
	for i, name := range []string{"struct+nu_SF3_AAG21.dat", "fluxes_SF3_AAG21.dat", "Cs_obs.dat"} {
		f, err := z.Open("SolarModels/" + name)
		if err != nil {
			return "", "", "", err
		}
		b, e := io.ReadAll(f)
		closeErr := f.Close()
		if e != nil {
			return "", "", "", e
		}
		if closeErr != nil {
			return "", "", "", closeErr
		}
		files[i] = string(b)
	}
	return files[0], files[1], files[2], nil
}

// Measurements are inversions, not simulated values. Radius coordinates
// in the paired columns are NOT the same. Use a separate point per series.
type Measurement struct{ Radius, Value, Sigma float64 }

type Model struct {
	Points         []Point
	Sound, Density []Measurement
	Flux           [8]float64 // pp, pep, hep, 7Be, 8B, 13N, 15O, 17F
}

type Point struct {
	Radius, Temperature, Density, Sound, X, Y, Z float64
	ElectronDensity                              float64     // n_e / N_A in cgs
	Source                                       [8]float64  // d(fraction)/d(r/R), not a fraction per mass bin
	Metals                                       [26]float64 // C12..Ni; in the original header order
}

func parse(line string, n int) ([]float64, error) {
	fields := strings.Fields(line)
	if len(fields) != n {
		return nil, fmt.Errorf("SF-III: expected %d fields, got %d", n, len(fields))
	}
	values := make([]float64, n)
	for i, s := range fields {
		x, e := strconv.ParseFloat(s, 64)
		if e != nil || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, fmt.Errorf("SF-III: invalid column %d: %q", i, s)
		}
		values[i] = x
	}
	return values, nil
}

// Load reads the embedded model and inversions without evolving a star.
// Conversions match the archive's
// ReadMe.md and the column headers (including the unlisted dm column).
func Load() (Model, error) {
	var m Model
	structure, fluxes, bison, e := members()
	if e != nil {
		return m, fmt.Errorf("SF-III: restore the v1.2 archive in sf3/data: %w", e)
	}
	for _, line := range strings.Split(structure, "\n") {
		if line == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		v, err := parse(line, 47)
		if err != nil {
			return m, err
		}
		p := Point{Radius: v[0], Temperature: math.Pow(10, v[4]), Density: 1000 * math.Pow(10, v[6]), Sound: v[7] / 100,
			ElectronDensity: math.Pow(10, v[17]), X: v[18], Y: v[19] + v[20]}
		copy(p.Metals[:], v[21:])
		for _, z := range p.Metals {
			p.Z += z
		}
		copy(p.Source[:], v[9:17])
		m.Points = append(m.Points, p)
	}
	for _, line := range strings.Split(bison, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		v, err := parse(line, 6)
		if err != nil {
			return m, err
		}
		m.Sound = append(m.Sound, Measurement{v[0], v[1] / 100, v[2] / 100})
		m.Density = append(m.Density, Measurement{v[3], v[4] * 1000, v[5] * 1000})
	}
	for _, line := range strings.Split(fluxes, "\n") {
		if !strings.HasSuffix(strings.TrimSpace(line), "Flux") {
			continue
		}
		v, err := parse(strings.TrimSuffix(strings.TrimSpace(line), "Flux"), 8)
		if err != nil {
			return m, err
		}
		copy(m.Flux[:], v)
	}
	if len(m.Points) != 2001 || len(m.Sound) != 37 || m.Flux[0] <= 0 {
		return m, fmt.Errorf("incomplete B23 AAG21/BiSON input; check sf3/data")
	}
	return m, nil
}
