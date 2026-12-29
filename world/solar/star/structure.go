package star

import (
	"fmt"
	"math"
)

// Mesh faces have fixed enclosed mass. A tiny central ball avoids log 0;
// the envelope is resolved down to a few 10^-13 solar masses per zone.
const core = 144
const envelope = core + 56
const cells = envelope + 132

var mesh = func() (m [cells]float64) {
	for i := range m {
		u := 1.5 * float64(i) / core
		s := u * u * u
		if i > core {
			s = 3.375 + .04*float64(i-core)
		}
		if i > envelope {
			s = 5.615 + 24.26*float64(i-envelope)/(cells-1-envelope)
		}
		m[i] = mass * (-math.Expm1(-s))
	}
	m[0] = 1e-8 * mass
	m[cells-1] = mass
	return
}()

// Log radius, luminosity, pressure and temperature on each outer face.
// Composition belongs to the entire cell immediately inside that face.
type face [4]float64
type cell struct {
	F    face
	X, Z float64
}
type State struct {
	SF3    bool `json:"sf3,omitempty"`
	AgeMyr float64
	Alpha  float64
	CNO    bool
	Grid   [cells]cell
}

type local struct {
	r, l, p, t float64
	gas
	rates
	grad, rad float64
}

func (s *State) layer(i int, left, right face) local {
	z := s.Grid[i]
	m := mesh[i]
	var r, l float64
	if i > 0 {
		m = (m + mesh[i-1]) * .5
		r = math.Cbrt(.5 * (math.Exp(3*left[0]) + math.Exp(3*right[0])))
		l = .5 * (math.Exp(left[1]) + math.Exp(right[1]))
	} else {
		left = right
		r, l = math.Exp(right[0]), math.Exp(right[1])
	}
	p := math.Exp(.5 * (left[2] + right[2]))
	t := math.Exp(.5 * (left[3] + right[3]))
	g := s.eos(p, t, z.X, z.Z)
	k := opacity(t, g.rho, z.X, z.Z)
	gr, rad := transport(g, k, p, t, m, r, l, s.Alpha)
	return local{r, l, p, t, g, s.fusion(t, g.rho, z.X, z.Z, s.CNO), gr, rad}
}

func dm(i int) float64 {
	if i == 0 {
		return mesh[0]
	}
	return mesh[i] - mesh[i-1]
}

// Integrated shell equations: differences of volume, luminosity, pressure
// and log temperature. asinh is just a scaling: a-b = 2 sqrt(ab) *
// sinh(log(a/b)/2). No calibration data enter these equations.
func (s *State) residual(i int, left, right face) face {
	if i == cells {
		r, l, p, t := math.Exp(left[0]), math.Exp(left[1]), math.Exp(left[2]), math.Exp(left[3])
		last := s.Grid[cells-1]
		g := s.eos(p, t, last.X, last.Z)
		k := opacity(t, g.rho, last.X, last.Z)
		return face{math.Log(1.5 * p * k * r * r / (grav * mass)), math.Log(4 * pi * r * r * sigma * t * t * t * t / l)}
	}
	a := s.layer(i, left, right)
	d := dm(i)
	if i == 0 {
		return face{3*right[0] - math.Log(3*d/(4*pi*a.rho)), right[1] - math.Log(d*a.heating)}
	}
	vol := math.Exp(1.5 * (left[0] + right[0]))
	lum := math.Exp(.5 * (left[1] + right[1]))
	dp := grav * .5 * (mesh[i] + mesh[i-1]) * d / (4 * pi * a.r * a.r * a.r * a.r)
	return face{
		3*(right[0]-left[0]) - 2*math.Asinh(3*d/(8*pi*a.rho*vol)),
		right[1] - left[1] - 2*math.Asinh(d*a.heating/(2*lum)),
		right[2] - left[2] + 2*math.Asinh(dp/(2*a.p)),
		right[3] - left[3] - a.grad*(right[2]-left[2]),
	}
}

// Eliminate pressure and temperature increments from the centre out.
// Each interface only couples adjacent faces, so a 4x4 solve suffices.
// Three right hand sides carry the affine function of the next pair.
type affine [3]float64

func (a affine) value(p, t float64) float64 { return a[0] + a[1]*p + a[2]*t }

type block [4][7]float64

func (a *block) solve(n int) bool {
	for j := 0; j < n; j++ {
		p := j
		for i := j + 1; i < n; i++ {
			if math.Abs(a[i][j]) > math.Abs(a[p][j]) {
				p = i
			}
		}
		if math.Abs(a[p][j]) < 1e-14 {
			return false
		}
		a[p], a[j] = a[j], a[p]
		piv := a[j][j]
		for k := j; k < 7; k++ {
			a[j][k] /= piv
		}
		for i := 0; i < n; i++ {
			if i == j {
				continue
			}
			f := a[i][j]
			for k := j; k < 7; k++ {
				a[i][k] -= f * a[j][k]
			}
		}
	}
	return true
}

func (s *State) correction(delta *[cells]face) (float64, error) {
	const h = 1e-6
	var tab [cells][4]affine
	var prev face
	var peak float64
	for i := 0; i <= cells; i++ {
		var cur face
		if i < cells {
			cur = s.Grid[i].F
		}
		base := s.residual(i, prev, cur)
		var jl, jr [4]face
		for j := 0; j < 4; j++ {
			if i > 0 {
				v := prev
				v[j] += h
				jl[j] = s.residual(i, v, cur)
			}
			if i < cells {
				v := cur
				v[j] += h
				jr[j] = s.residual(i, prev, v)
			}
		}
		var a block
		n := 4
		if i == 0 || i == cells {
			n = 2
		}
		for j := 0; j < n; j++ {
			peak = max(peak, math.Abs(base[j]))
			a[j][4] = -base[j]
			if i > 0 {
				a[j][0] = (jl[2][j] - base[j]) / h
				a[j][1] = (jl[3][j] - base[j]) / h
				for k := 0; k < 2; k++ {
					f := (jl[k][j] - base[j]) / h
					v := tab[i-1][k]
					a[j][4] -= f * v[0]
					a[j][0] += f * v[1]
					a[j][1] += f * v[2]
				}
			}
			if i < cells {
				for k := 0; k < 2; k++ {
					a[j][n-2+k] = (jr[k][j] - base[j]) / h
					a[j][5+k] = -(jr[k+2][j] - base[j]) / h
				}
			}
		}
		if !a.solve(n) || math.IsNaN(peak) || math.IsInf(peak, 0) {
			return peak, fmt.Errorf("stellar Jacobian failed at shell %d (residual %.3g); check the composition and boundary guess", i, peak)
		}
		for k := 0; k < 2; k++ {
			if i > 0 {
				tab[i-1][2+k] = affine(a[k][4:])
			}
			if i < cells {
				tab[i][k] = affine(a[n-2+k][4:])
			}
		}
		prev = cur
	}
	var p, t float64
	for i := cells - 1; i >= 0; i-- {
		c := tab[i]
		p, t = c[2].value(p, t), c[3].value(p, t)
		delta[i] = face{c[0].value(p, t), c[1].value(p, t), p, t}
	}
	return peak, nil
}

func (s *State) relax() error {
	var step [cells]face
	var peak float64
	for it := 0; it < 75; it++ {
		var err error
		peak, err = s.correction(&step)
		if err != nil {
			return err
		}
		if peak < 2e-9 {
			return nil
		}
		limit := 1.
		for _, dv := range step {
			for _, v := range dv {
				limit = max(limit, math.Abs(v)/.45)
			}
		}
		for i, dv := range step {
			for k, v := range dv {
				s.Grid[i].F[k] += v / limit
			}
		}
	}
	return fmt.Errorf("at %.3f Myr, no hydrostatic convergence: residual %.3g; check the initial mixture or step size", s.AgeMyr, peak)
}

// Starting iterate only. Integrate pressure from a rough radius guess;
// all four fields, including the photosphere, are subsequently relaxed.
func seed(c Config) State {
	s := State{Alpha: c.Alpha, CNO: true}
	p := 1.2e5
	var outer float64
	for i := cells - 1; i >= 0; i-- {
		q := mesh[i] / mass
		u := math.Cbrt(-math.Log1p(-q))
		rr := .25*u + .083*u*u
		if i > core {
			d := -math.Log(max(1-q, 1e-15)) - 3.375
			rr = .56175 + .34*(1-math.Exp(-.30*d))
		}
		r := 6.957e10 * rr
		if i < cells-1 {
			rmid := .5 * (outer + r)
			p += grav * .5 * (mesh[i] + mesh[i+1]) * dm(i+1) / (4 * pi * rmid * rmid * rmid * rmid)
		}
		outer = r
		// Rough adiabatic outer envelope and radiative interior.
		temp := 5750. * math.Pow(p/1.2e5, .28)
		l := 2.9e33 * (-math.Expm1(-9 * q))
		s.Grid[i] = cell{face{math.Log(r), math.Log(l), math.Log(p), math.Log(temp)}, 1 - c.Y - c.Z, c.Z}
	}
	return s
}
