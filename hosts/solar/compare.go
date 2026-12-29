package solar

import (
	"fmt"
	"math"
	"sort"

	"github.com/origin-realm/origin/hosts/solar/sf3"
	"github.com/origin-realm/origin/hosts/solar/star"
)

const sf3Credit = "Yago Herrera & Aldo Serenelli, Standard Solar Models B23 / SF-III v1.2 (10.5281/zenodo.10822316) and Astrophysical S-factors for H-burning stars 1.0 (10.5281/zenodo.13945119), https://creativecommons.org/licenses/by/4.0/; AAG21 subset, converted, interpolated and integrated."

// Benchmark keeps GarStEC predictions and helioseismic inversions separate.
// Arrays along Radius are co-indexed, including the two endpoints.
type Benchmark struct {
	Credit     string      `json:"attribution"`
	Mixture    string      `json:"composition"`
	Radius     []float64   `json:"r_over_R"`
	Profiles   []Curve     `json:"b23_model_comparison"`
	Inversions []Inversion `json:"bison13_inversions"`
}
type Curve struct {
	Name       string    `json:"quantity"`
	Unit       string    `json:"unit"`
	Model      []float64 `json:"model"`
	B23        []float64 `json:"b23"`
	Difference []float64 `json:"model_minus_b23"`
}
type Inversion struct {
	Name     string    `json:"quantity"`
	Unit     string    `json:"unit"`
	Radius   []float64 `json:"r_over_R"`
	Model    []float64 `json:"model"`
	B23      []float64 `json:"b23"`
	Measured []float64 `json:"inferred"`
	Sigma    []float64 `json:"sigma"`
	Delta    []float64 `json:"model_minus_inferred"`
	DeltaB23 []float64 `json:"b23_minus_inferred"`
	RMS      float64   `json:"model_relative_rms"`
	RMSB23   float64   `json:"b23_relative_rms"`
}

// Both input grids include r=0 and r=1. No core extrapolation.
func interpolate(r float64, grid, values []float64) float64 {
	j := sort.SearchFloat64s(grid, r)
	if grid[j] == r {
		return values[j]
	}
	u := (r - grid[j-1]) / (grid[j] - grid[j-1])
	return values[j-1] + u*(values[j]-values[j-1])
}

func inversion(c Curve, points []sf3.Measurement, grid, stellarR, stellar []float64) Inversion {
	o := Inversion{Name: c.Name, Unit: c.Unit}
	for _, p := range points {
		v := interpolate(p.Radius, stellarR, stellar)
		ref := interpolate(p.Radius, grid, c.B23)
		o.Radius = append(o.Radius, p.Radius)
		o.Model = append(o.Model, v)
		o.B23 = append(o.B23, ref)
		o.Measured = append(o.Measured, p.Value)
		o.Sigma = append(o.Sigma, p.Sigma)
		o.Delta = append(o.Delta, v-p.Value)
		o.DeltaB23 = append(o.DeltaB23, ref-p.Value)
		o.RMS += math.Pow(v/p.Value-1, 2)
		o.RMSB23 += math.Pow(ref/p.Value-1, 2)
	}
	o.RMS = math.Sqrt(o.RMS / float64(len(points)))
	o.RMSB23 = math.Sqrt(o.RMSB23 / float64(len(points)))
	return o
}

// Integrate the published density in r/R, not in mass. Tiny negative
// interpolation tails in the archive are rounded up to zero for the CDF.
func cumulative(radius, density []float64) []float64 {
	out := make([]float64, len(radius))
	for i := 1; i < len(out); i++ {
		out[i] = out[i-1] + (radius[i]-radius[i-1])*(max(0, density[i])+max(0, density[i-1]))/2
	}
	sum := out[len(out)-1]
	for i := range out {
		out[i] /= sum
	}
	return out
}

func (out *Sun) compareSF3(s *star.State) error {
	data, err := sf3.Load()
	if err != nil {
		return err
	}
	z := &Benchmark{Credit: sf3Credit, Mixture: "AAG21"}
	v := out.Frames[out.Step]
	var r []float64
	var local [6][]float64
	for _, p := range v.Layers {
		r = append(r, p.Radius)
		for k, val := range [...]float64{p.Sound, p.Density, p.T, p.X, p.Y, p.Z} {
			local[k] = append(local[k], val)
		}
	}
	for i, name := range []string{"sound", "density", "temperature", "X", "Y", "Z"} {
		z.Profiles = append(z.Profiles, Curve{Name: name, Unit: []string{"m/s", "kg/m³", "K", "1", "1", "1"}[i]})
	}
	for _, p := range data.Points {
		z.Radius = append(z.Radius, p.Radius)
		for k, ref := range [...]float64{p.Sound, p.Density, p.Temperature, p.X, p.Y, p.Z} {
			c := &z.Profiles[k]
			x := interpolate(p.Radius, r, local[k])
			c.Model = append(c.Model, x)
			c.B23 = append(c.B23, ref)
			c.Difference = append(c.Difference, x-ref)
		}
	}
	for k, obs := range [][]sf3.Measurement{data.Sound, data.Density} {
		z.Inversions = append(z.Inversions, inversion(z.Profiles[k], obs, z.Radius, r, local[k]))
	}

	const source = "B23 SF-III AAG21 (prediction)"
	for i, label := range []string{"c centre", "rho centre", "T centre", "X centre", "Y centre", "Z centre"} {
		c := z.Profiles[i]
		out.add(label, c.Unit, c.Model[0], c.B23[0], source, false)
	}
	top := data.Points[len(data.Points)-1]
	out.add("surface Y", "1", v.Layers[len(v.Layers)-1].Y, top.Y, source, false)
	nu := s.Sources()
	f := nu.Total()
	const units = "cm^-2 s^-1"
	for k, name := range []string{"pp", "pep", "Be7", "B8", "CN (N13+O15)"} {
		j := [...]int{0, 1, 3, 4, 5}[k]
		ref := data.Flux[j]
		if k == 4 {
			ref += data.Flux[6]
		}
		out.add(name, units, f[k], ref, source, false)
		if f[k] == 0 {
			continue
		} // no normalized source for disabled CNO
		if f[k] < 0 {
			return fmt.Errorf("negative %s rate; check reaction network", name)
		}
		density := make([]float64, len(data.Points))
		for i, p := range data.Points {
			density[i] = p.Source[j]
			if k == 4 {
				density[i] = (data.Flux[5]*p.Source[5] + data.Flux[6]*p.Source[6]) / ref
			}
		}
		c := Curve{Name: name + " cumulative", Unit: "1", B23: cumulative(z.Radius, density)}
		for i, x := range z.Radius {
			u := nu.Fraction(x, k)
			c.Model = append(c.Model, u)
			c.Difference = append(c.Difference, u-c.B23[i])
		}
		z.Profiles = append(z.Profiles, c)
	}
	// This inferred total includes ON. Never label the steady-CN proxy
	// as an independent measurement or an exact total CNO calculation.
	out.add("CN proxy vs CNO", units, f[4], 6.6e8, "Borexino 2022 (total CNO)", false)
	for i, ref := range [...]float64{5.971e10, 1.448e8, 4.80e9, 5.16e6} {
		out.add([...]string{"pp", "pep", "Be7", "B8"}[i], units, f[i], ref, "Bergstrom 2016 (L-constrained fit)", false)
	}
	out.SF3 = z
	return nil
}
