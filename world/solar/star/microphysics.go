// Package star evolves a one-solar-mass star in Lagrangian mass shells.
// Internally cgs, except for the S-factor expansion (keV barns).
package star

import (
	"math"

	"github.com/origin-realm/origin/world/solar/sf3"
)

const (
	grav  = 6.67430e-8
	sigma = 5.670374419e-5
	light = 2.99792458e10
	kB    = 1.380649e-16
	amu   = 1.66053906660e-24
	keV   = 1.602176634e-9
	e2    = 2.30707755e-19 // Gaussian charge squared, erg cm
	mass  = 1.3271244e26 / grav
	au    = 1.495978707e13
	pi    = math.Pi
)

// Pressure and temperature are independent variables. The first and second
// ionization stages of helium share the same electron pressure as hydrogen.
// Moments of charge and ionization energy give the Saha derivatives at
// constant pressure, including the latent heat, without differencing cp.
type gas struct{ rho, cp, delta, ad, gamma float64 }

// V2 uses the AAG21 surface mixture normalized to unit metal mass.
// Ion, electron, Debye and C+N number moments per Z, see TestMixture.
// No total abundance or radial stellar profile is imported from B23.
const (
	ionsZ      = 0.05746941793976674
	electronsZ = 0.4953642597517787
	debyeZ     = 5.550865857367289
	catalystsZ = 0.018873570417059983
)

func (s *State) eos(p, t, x, z float64) gas {
	y := 1 - x - z
	h := y / 4
	ions := x + h + z/16
	eZ, screenZ := 7*z/16, 4.5*z
	if s.SF3 {
		ions = x + h + ionsZ*z
		eZ = electronsZ * z
		screenZ = debyeZ * z
	}
	rad := 4 * sigma / (3 * light) * t * t * t * t
	pg := p - rad
	b := rad / pg
	e := x + 2*h + eZ
	var deT, deP, heat float64
	if t < 1e6 {
		// Metals supply a small background of electrons; transition to
		// fully ionized gas continuously at high T (pressure ionization
		// and excited atomic levels are not represented).
		u := min(1, t/1e6)
		m := z * (1./80 + (7./16-1./80)*u*u)
		if s.SF3 {
			m = z * (1./80 + (electronsZ-1./80)*u*u)
		}
		a1, a2, a3 := 157803./t, 285335./t, 631515./t
		w := 2.41468e15 * t * math.Sqrt(t) * kB * t / pg
		ih, i1, i2 := w*math.Exp(-a1), 4*w*math.Exp(-a2), w*math.Exp(-a3)
		e = m + x*math.Sqrt(ih*ions/(x+ih*ions))
		var v, c, q float64
		for iter := 0; iter < 16; iter++ {
			f := 1 + ions/e
			H, A, B := ih*f, i1*f, i2*f
			H /= 1 + H
			p0 := 1 / (1 + A + A*B)
			p1, p2 := p0*A, p0*A*B
			zHe := p1 + 2*p2
			uHe := a2*p1 + (a2+a3)*p2
			vh := x * H * (1 - H)
			v = vh + h*(p1+4*p2-zHe*zHe)
			c = vh*a1 + h*(p1*a2+2*p2*(a2+a3)-zHe*uHe)
			q = vh*a1*a1 + h*(p1*a2*a2+p2*(a2+a3)*(a2+a3)-uHe*uHe)
			diff := (m + x*H + h*zHe - e) / (1 + v*ions/e/(ions+e))
			e += diff
			if math.Abs(diff) < 1e-13 {
				break
			}
		}
		d := ions / e / (ions + e)
		deT = ((2.5+4*b)*v + c + 2*(m-z/80)) / (1 + v*d)
		deP = -(1 + b) * v / (1 + v*d)
		heat = (2.5+4*b-deT*d)*c + q
		// Blend off the ideal Saha neutral remnant above 0.3 MK.
		if t > 3e5 {
			f := (t - 3e5) / 7e5
			blend := f * f * (3 - 2*f)
			deT = deT*(1-blend) + (x+2*h+eZ-e)*6*f*(1-f)*t/7e5
			deP *= 1 - blend
			heat *= 1 - blend
			e += (x + 2*h + eZ - e) * blend
		}
	}
	n := ions + e
	rho := pg * amu / (n * kB * t)
	delta := 1 + 4*b + deT/n
	cp := kB / amu * (2.5*(n+deT) + heat + 4*b*n*(4+delta))
	ad := p * delta / (rho * t * cp)
	ideal := gas{rho, cp, delta, ad, 1 / (1 + b - deP/n - delta*ad)}
	if t <= 3e5 {
		return ideal
	}
	// Weakly coupled, nonrelativistic, fully ionized limit. Use the
	// leading Fermi virial and Debye-Hückel pressure terms, not the
	// zero-temperature degeneracy pressure added to an ideal gas.
	num := ions + x + 2*h + eZ
	dens := pg * amu / (num * kB * t)
	var id, fermi, dh float64
	for range 4 {
		ne := dens / amu * (x + 2*h + eZ)
		k2 := 4 * pi * e2 * dens / amu * (2*x + 1.5*y + screenZ) / (kB * t)
		id = dens * num * kB * t / amu
		fermi = ne * kB * t * ne / (8 * math.Sqrt2 * 2.41468e15 * t * math.Sqrt(t))
		dh = -kB * t * k2 * math.Sqrt(k2) / (24 * pi)
		dens *= 1 + (pg-id-fermi-dh)/(id+2*fermi+1.5*dh)
	}
	chiR := (id + 2*fermi + 1.5*dh) / p
	chiT := (id - .5*(fermi+dh) + 4*rad) / p
	cv := (1.5*(id-.5*fermi-dh) + 12*rad) / (dens * t)
	gamma := chiR + p*chiT*chiT/(dens*t*cv)
	specific := cv * gamma / chiR
	d := chiT / chiR
	f := min(1, (t-3e5)/7e5)
	f = f * f * (3 - 2*f)
	return gas{rho + f*(dens-rho), cp + f*(specific-cp), delta + f*(d-delta),
		ad + f*(p*d/(dens*t*specific)-ad), ideal.gamma + f*(gamma-ideal.gamma)}
}

// Gamow peak quadrature with the first width correction. SFII Table I:
// S(0), S'(0), S”(0) in keV barn and successive keV derivatives.
type cross struct{ charge, reducedMass, s, ds, dds float64 }

// Nuclear masses in u matter even in the exponential of the rate.
const (
	proton    = 1.00727647
	helion    = 3.01493225
	alphaMass = 4.00150618
	beryllium = 7.014735
	nitrogen  = 13.999236
)

var (
	pp   = cross{1, proton / 2, 4.01e-22, 4.49e-24, 0}
	he33 = cross{4, helion / 2, 5.21e3, -4.9, .022}
	he34 = cross{4, helion * alphaMass / (helion + alphaMass), .56, -3.6e-4, 1.51e-7}
	be17 = cross{4, beryllium * proton / (beryllium + proton), .0208, -3.1e-5, 2.3e-7}
	n14  = cross{7, nitrogen * proton / (nitrogen + proton), 1.66, -.0033, 4.4e-5}
)

func (r cross) rate(kt, screen float64) float64 {
	eg := 2 * pi * pi / (137.035999 * 137.035999) * r.charge * r.charge * r.reducedMass * amu * light * light / keV
	e := math.Cbrt(.25 * eg * kt * kt)
	s := r.s + e*(r.ds+.5*e*r.dds)
	s += kt * (5*s/(36*e) + 5./6*(r.ds+e*r.dds) + e*r.dds/3)
	return math.Sqrt(32*e*keV/(3*r.reducedMass*amu)) * s / kt * 1e-24 * math.Exp(-3*e/kt+r.charge*screen)
}

// Local rates per gram per second: energy deposited [erg], burned H [g],
// neutrino numbers and the CNO contribution to heating.
type rates struct{ heating, burned, pp, be, boron, cn, pep, cnCount float64 }

func withSF3(id string, r cross) cross {
	r.s, r.ds, r.dds = sf3.Factor(id)
	return r
}

var (
	pp3   = withSF3("S11", pp)
	sf33  = withSF3("S33", he33)
	sf34  = withSF3("S34", he34)
	sf17  = withSF3("S17", be17)
	sf114 = withSF3("S114", n14)
)

func (s *State) fusion(t, rho, x, z float64, cno bool) rates {
	pp, he33, he34, be17, n14 := pp, he33, he34, be17, n14
	screenZ := 4.5 * z
	if s.SF3 {
		pp, he33, he34, be17, n14 = pp3, sf33, sf34, sf17, sf114
		screenZ = debyeZ * z
	}
	if t < 1e6 {
		return rates{}
	}
	t6 := t * 1e-6
	kt := kB * t / keV
	n := rho / amu
	p, he := n*x, n*(1-x-z)/4
	// Salpeter weak screening. The metal contribution is the AAG21
	// charge moment in v2; v1 uses an oxygen proxy.
	screen := e2 / (kB * t) * math.Sqrt(4*pi*e2*n*(2*x+1.5*(1-x-z)+screenZ)/(kB*t))
	rpp := .5 * p * p * pp.rate(kt, screen)
	re := rho * (1 + x) / 2
	// Preserve the pre-radiative-correction value in existing v1 accounts.
	pep := rpp * 1.102e-4 * re / math.Sqrt(t6) * (1 + .02*(t6-16))
	if s.SF3 {
		re = rho * (x + (1-x-z)/2 + electronsZ*z)
		pep = rpp * pepRatioSF3(t6, re)
	}
	// Quasi-steady ³He: pp + pep = 2 r33 + r34. Positive root,
	// rationalized so that the rare branches cannot cancel away.
	a, b := he33.rate(kt, screen), he*he34.rate(kt, screen)
	n3 := 2 * (rpp + pep) / (b + math.Sqrt(b*b+4*a*(rpp+pep)))
	I := .5 * a * n3 * n3
	decay := 5.60e-9 * re / math.Sqrt(t6) * (1 + .004*(t6-16))
	capture := p * be17.rate(kt, screen)
	II := n3 * b * decay / (decay + capture)
	III := n3 * b * capture / (decay + capture)
	var cn float64
	if cno {
		// The CN bottleneck: initial C+N represented by equilibrium ¹⁴N.
		cat := n * .23 * z / 14
		if s.SF3 {
			cat = n * catalystsZ * z
		}
		cn = p * cat * n14.rate(kt, screen)
	}
	cycles := I + II + III + cn
	// Subtract escaping neutrinos before solving the luminosity equation.
	q := (cycles*26.731 - rpp*.267 - pep*1.445 - II*.813 - III*6.735 - cn*1.706) * 1e3 * keV
	return rates{q / rho, 4 * amu * cycles / rho, rpp / rho, II / rho, III / rho, cn * (26.731 - 1.706) * 1e3 * keV / rho, pep / rho, cn / rho}
}

// Mixing length l=alpha*Hp. y² is the excess of the actual gradient over
// the moving element's gradient. Balance radiation + convection against
// the whole flux. A y³ + y² + B y = radiative - adiabatic.
func transport(g gas, k, p, t, m, r, l, alpha float64) (grad, rad float64) {
	rad = 3 * k * p * l / (64 * pi * sigma * grav * m * t * t * t * t)
	if rad <= g.ad {
		return rad, rad
	}
	hp := p * r * r / (g.rho * grav * m)
	v := alpha * math.Sqrt(p*g.delta/(8*g.rho))
	chi := 16 * sigma * t * t * t / (3 * k * g.rho * g.rho * g.cp)
	a := v * alpha * hp / (2 * chi)
	b := 4.5 / a
	d := rad - g.ad
	y := min(math.Sqrt(d), math.Cbrt(d/a), d/b)
	for i := 0; i < 8; i++ {
		dy := (y*((a*y+1)*y+b) - d) / (3*a*y*y + 2*y + b)
		y -= dy
		if math.Abs(dy) < 1e-13*y {
			break
		}
	}
	return g.ad + y*(y+b), rad
}

// SF-III eq. (20), including the radiative correction; ne is the
// electron number density in Avogadro units (rho/mu_e in cgs).
func pepRatioSF3(t6, ne float64) float64 {
	return 1.130e-4 * ne / math.Sqrt(t6) * (1 + .02*(t6-16))
}
