package gridscale

import "math"

// The DEM stores cell averages, NOT point samples. A quartic needs exactly
// five constraints: two shared traces and slopes, and one volume. The same
// construction is applied to columns of ordinates. A constant meridian
// profile therefore stays independent of longitude, including the last
// few metres to the pole.
type profile [5]float64
type tensor [5]profile

// The metres below are a reference scale for the angular control net only.
// Normalize away that scale in the returned slope, preserving the original
// control-net arithmetic even when the public sphere radius changes.
func trace(a, b, c, d, metres float64) (float64, float64) {
	// A four-volume face estimate. The -1/12 term is exact on cubics;
	// at full width use -1/8 to share more curvature with the common face
	// rather than leaving it to the centre coefficient. The narrow-ring
	// limit retains the conservative cubic trace and damps slope extrapolation.
	f := math.Min(1, metres/legacyMinute*8)
	h := .5*(b+c) + (1./12+f/24)*(b-a+c-d)
	slope := ((c - b) + f*(3*(c-b)-(d-a))/12) / metres
	return h, slope * metres
}

func quartic(v profile, metres float64, mass profile, ends int, polar [2]float64) profile {
	l, a := trace(v[0], v[1], v[2], v[3], metres)
	r, b := trace(v[1], v[2], v[3], v[4], metres)
	if ends < 0 {
		l, a = polar[0], 0
	}
	if ends > 0 {
		r, b = polar[1], 0
	}
	p := profile{l, l + a/4, 0, r - b/4, r}
	// Work with offsets. This preserves the constant solution exactly.
	d := 0.
	for _, i := range [...]int{0, 1, 3, 4} {
		d += (p[i] - v[2]) * mass[i]
	}
	p[2] = v[2] - d/mass[2]
	return p
}
func stripMass(row int) (m profile) {
	base, sg := float64(row), 1.
	if row >= Height/2 {
		base, sg = float64(Height-row), -1
	}
	sum := 0.
	for k, t := range nodes {
		b := bern4(t)
		w := weights8[k] * math.Sin(Arc*(base+sg*t))
		sum += w
		for i := range b {
			m[i] += w * b[i]
		}
	}
	for i := range m {
		m[i] /= sum
	}
	return
}
func bern4(t float64) profile {
	a := 1 - t
	u, v := a*a, t*t
	return profile{u * u, 4 * t * a * u, 6 * u * v, 4 * t * a * v, v * v}
}
func (p *tensor) point(x, t float64) float64 {
	u, v := bern4(x), bern4(t)
	h := 0.
	for j := range p {
		r := 0.
		for i := range u {
			r += p[j][i] * u[i]
		}
		h += r * v[j]
	}
	return h
}

func fit(heights tensor, row int, poles [2]float64) *tensor {
	uniform := profile{.2, .2, .2, .2, .2}
	for j := range heights {
		r := max(0, min(Height-1, row+j-2))
		heights[j] = quartic(heights[j], legacyMinute*band(float64(r)+.5), uniform, 0, poles)
	}
	mass := stripMass(row)
	end := 0
	if row == 0 {
		end = -1
	}
	if row == Height-1 {
		end = 1
	}
	p := new(tensor)
	for i := 0; i < 5; i++ {
		v := profile{}
		for j := range v {
			v[j] = heights[j][i]
		}
		w := quartic(v, legacyMinute, mass, end, poles)
		for j := range w {
			p[j][i] = w[j]
		}
	}
	return p
}

// Invert the area fraction locally. Never subtract two almost equal global
// latitudes. Use the polar half-angle identity in the singular end rows.
func angle(row int, y float64) float64 {
	if y == 0 || y == 1 {
		return y
	}
	if row == 0 {
		return 2 * math.Asin(math.Sqrt(y)*math.Sin(.5*Arc)) / Arc
	}
	if row == Height-1 {
		return 1 - 2*math.Asin(math.Sqrt(1-y)*math.Sin(.5*Arc))/Arc
	}
	base, sg := float64(row), 1.
	if row >= Height/2 {
		base, sg = float64(Height-row), -1
	}
	a := 2 * math.Sin(.5*Arc) * math.Sin(Arc*(base+sg*.5)) / Arc
	t := y
	for i := 0; i < 4; i++ {
		d := (areaY(row, t) - y) * a / math.Sin(Arc*(base+sg*t))
		t -= d
		if math.Abs(d) < 2e-15 {
			break
		}
	}
	return t
}

var nodes = [...]float64{.019855071751231884, .10166676129318663, .2372337950418355, .4082826787521751, .5917173212478249, .7627662049581645, .8983332387068134, .9801449282487681}
var weights8 = [...]float64{.05061426814518813, .11119051722668724, .15685332293894364, .18134189168918099, .18134189168918099, .15685332293894364, .11119051722668724, .05061426814518813}
