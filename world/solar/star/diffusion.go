package star

import "math"

// Every unstable region is homogenized by mass, including any transient
// central one. The photospheric skin above the largest unstable envelope
// shares that envelope's composition. Convective flags remain local.
func (s *State) mix() int {
	lo := cells
	for i := 0; i < cells; {
		v := s.ratesAt(i)
		if v.rad <= v.ad {
			i++
			continue
		}
		j := i + 1
		for ; j < cells; j++ {
			b := s.ratesAt(j)
			if b.rad <= b.ad {
				break
			}
		}
		if v.r > math.Exp(s.Grid[cells-1].F[0])/2 && j-i > 3 && lo == cells {
			lo = i
			j = cells
		}
		var x, z, m float64
		for k := i; k < j; k++ {
			x += dm(k) * s.Grid[k].X
			z += dm(k) * s.Grid[k].Z
			m += dm(k)
		}
		for k := i; k < j; k++ {
			s.Grid[k].X = x / m
			s.Grid[k].Z = z / m
		}
		i = j
	}
	if lo == cells {
		return -1
	}
	return lo
}

// Thoul, Bahcall & Loeb (1994), Eqs. (1)-(5), units in §2. Solve a
// conservative backward Euler system for X first; proxy all metals by O
// drifting in this background. Y=1-X-Z carries the compensating mass.
// In a well-mixed envelope the last unknown represents its entire mass.
func (s *State) settle(dt float64, base int) {
	if base <= 0 {
		return
	}
	const unit = 6.957e10
	type flux struct{ area, dp, dt, dr, x float64 }
	var fc [cells]flux
	for i := 0; i < base; i++ {
		a, b := s.ratesAt(i), s.ratesAt(i+1)
		x := .5 * (s.Grid[i].X + s.Grid[i+1].X)
		t := math.Exp(s.Grid[i].F[3])
		r := math.Exp(s.Grid[i].F[0])
		dr := (b.r - a.r) / unit
		fc[i] = flux{4 * pi * r * r * 100 * unit * (dt / 6e7) * math.Pow(t/1e7, 2.5),
			math.Log(b.p/a.p) / dr, math.Log(b.t/a.t) / dr, dr, x}
	}
	for _, hydrogen := range []bool{true, false} {
		var l, d, u, rhs [cells]float64
		for i := 0; i <= base; i++ {
			m := dm(i)
			if i == base {
				m = mass - mesh[base-1]
			}
			d[i] = m
			rhs[i] = m * s.Grid[i].Z
			if hydrogen {
				rhs[i] = m * s.Grid[i].X
			}
		}
		for i := 0; i < base; i++ {
			f := fc[i]
			x := f.x
			var drive, diff float64
			if hydrogen {
				drive = (-2.09+3.15*x-1.07*x*x)*f.dp + (-2.18+3.12*x-.96*x*x)*f.dt
				// C_H=n_H/n_e ~ 2X/(1+X).
				diff = (1.51 - 1.85*x + .85*x*x) / ((1 + x) * f.dr)
			} else {
				a, b := s.Grid[i].X, s.Grid[i+1].X
				dc := math.Log(b*(1+a)/(a*(1+b))) / f.dr
				drive = (.15+1.34*x-.89*x*x)*f.dp + (.53+1.99*x-.72*x*x)*f.dt + (.08+.58*x-.28*x*x)*dc
			}
			// Outward flux = left*X_i - right*X_{i+1}. Add with
			// opposite signs to neighbours. No boundary mass flux.
			left, right := f.area*(max(0, drive)+diff), f.area*(max(0, -drive)+diff)
			d[i] += left
			u[i] -= right
			l[i+1] -= left
			d[i+1] += right
		}
		for i := 1; i <= base; i++ {
			q := l[i] / d[i-1]
			d[i] -= q * u[i-1]
			rhs[i] -= q * rhs[i-1]
		}
		for i := base; i >= 0; i-- {
			if i < base {
				rhs[i] -= u[i] * rhs[i+1]
			}
			rhs[i] /= d[i]
		}
		for i := range s.Grid {
			val := rhs[min(i, base)]
			if hydrogen {
				s.Grid[i].X = val
			} else {
				s.Grid[i].Z = val
			}
		}
	}
}
