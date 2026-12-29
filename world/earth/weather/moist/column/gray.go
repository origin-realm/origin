package column

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
)

// GrayForcing explicitly opts an ocean column into the Frierson aquaplanet
// scaffold, not the production radiation scheme. Set ShortwaveWPerM2 to nil
// for Eq. (2)'s annual-mean net insolation; an override is already net of albedo.
type GrayForcing struct {
	LatitudeRad     float64
	ShortwaveWPerM2 *float64
}

type GrayFlux struct {
	UpWPerM2, DownWPerM2 []float64 // bottom interface first
	NetTOAWPerM2         float64   // positive into column+surface
	ShortwaveWPerM2      float64
}

func (w *step) gray(f GrayForcing) {
	if w.state.Ground.Kind != "ocean" || !finite(f.LatitudeRad) || math.Abs(f.LatitudeRad) > math.Pi/2 {
		w.err = fmt.Errorf("gray radiation requires an aquaplanet ocean column and valid latitude")
		return
	}
	layers := w.state.Layers
	n := len(layers)
	sin, _ := nearest.Sincos(f.LatitudeRad)
	sin2 := sin * sin
	sw := 938.4 * 0.25 * (1 + 1.4*0.25*(1-3*sin2))
	if f.ShortwaveWPerM2 != nil {
		sw = *f.ShortwaveWPerM2
	}
	if !finite(sw) || sw < 0 {
		w.err = fmt.Errorf("invalid net aquaplanet insolation")
		return
	}
	up, down := grayLongwave(layers, w.state.Ground.SkinK, sin2, w.airT)
	scale := w.state.AreaM2 * w.dt
	for i := 0; i <= n; i++ {
		lower, upper := w.ground(), w.ext()
		if i > 0 {
			lower = cell(i-1, air)
		}
		if i < n {
			upper = cell(i, air)
		}
		w.move("gray-longwave", lower, upper, 0, (up[i]-down[i])*scale, false, false)
	}
	w.move("gray-shortwave", w.ext(), w.ground(), 0, sw*scale, false, false)
	w.out.Radiation = GrayFlux{up, down, sw - up[n], sw}
}

func grayLongwave(layers []Layer, skinK, sin2 float64, airT func(int) float64) ([]float64, []float64) {
	n := len(layers)
	surfaceTau := 6 - 4.5*sin2
	ps := layers[0].BottomPa
	tau := func(p float64) float64 {
		r := p / ps
		r2 := r * r
		return surfaceTau * (float64(0.1*r) + float64(0.9*float64(r2*r2)))
	}
	blackbody := func(t float64) float64 {
		t2 := t * t
		return 5.6734e-8 * float64(t2*t2)
	}
	up, down := make([]float64, n+1), make([]float64, n+1)
	transmission, emission := make([]float64, n), make([]float64, n)
	up[0] = blackbody(skinK)
	for i, l := range layers {
		d := tau(l.BottomPa) - tau(l.TopPa)
		transmission[i] = nearest.Exp(-d)
		absorbed := 1 - transmission[i]
		if d < 1e-5 {
			// Factored small-depth series, so very thin layers still emit.
			absorbed = d * (1 - d/2 + float64(d*d)/6)
		}
		emission[i] = absorbed * blackbody(airT(i))
		up[i+1] = float64(up[i]*transmission[i]) + emission[i]
	}
	for i := n - 1; i >= 0; i-- {
		down[i] = float64(down[i+1]*transmission[i]) + emission[i]
	}
	return up, down
}
