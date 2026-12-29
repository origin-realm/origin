package gridscale

import "math"

type Stocks struct{ S, P float64 }

// Patch is a self-contained minute cell. Surface is a tensor in angular
// coordinates; the stock coefficients use local spherical-area coordinates.
type Patch struct {
	Version    string
	Source     SnapshotRef
	Row, Col   int
	Parents    [4]Level
	Surface    tensor
	Nodes      [4]Stocks // NW, NE, SW, SE
	Correction Stocks
}

func weight(i int, x, h float64) float64 {
	u := x*x*(3-2*x) + (1-2*x)*h*h
	if i == 0 {
		return 1 - u
	}
	return u
}

// B(t)=30t²(1−t)² has unit integral and zero value and slope on both edges.
// Use the centred expression to avoid subtracting close antiderivatives.
func bubble(a, b float64) float64 {
	x, h := (a+b)*.5, (b-a)*.5
	u := x * (1 - x)
	return 30 * (u*u + (1-6*u)*h*h/3 + h*h*h*h/5)
}

func (p *Patch) averageStocks(x0, y0, x1, y1 float64) (v Stocks) {
	x, y := (x0+x1)*.5, (y0+y1)*.5
	hx, hy := (x1-x0)*.5, (y1-y0)*.5
	for i, node := range p.Nodes {
		w := weight(i&1, x, hx) * weight(i>>1, y, hy)
		v.S += node.S * w
		v.P += node.P * w
	}
	w := bubble(x0, x1) * bubble(y0, y1)
	v.S += p.Correction.S * w
	v.P += p.Correction.P * w
	return v
}

// Eval returns the point at east fraction x and cumulative area fraction y.
func (p *Patch) Eval(x, y float64) Values {
	v := p.averageStocks(x, y, x, y)
	return Values{H: p.Surface.point(x, angle(p.Row, y)), S: v.S, P: v.P}
}

// Mean returns the area-weighted value of angular subcell (i,j) in an n×n
// split. Use n >= 1 and 0 <= i,j < n.
func (p *Patch) Mean(n, i, j int) Values {
	x0, x1 := float64(i)/float64(n), float64(i+1)/float64(n)
	y0, y1 := float64(j)/float64(n), float64(j+1)/float64(n)
	v := p.averageStocks(x0, areaY(p.Row, y0), x1, areaY(p.Row, y1))
	return Values{H: p.Surface.mean(p.Row, x0, y0, x1, y1), S: v.S, P: v.P}
}

// Tensor degree is four in each axis; the latitude integral includes the
// actual spherical strip density, not a planar or centre-point area.
func (p *tensor) mean(row int, x0, t0, x1, t1 float64) float64 {
	base, sign := float64(row), 1.
	if row >= Height/2 {
		base, sign = float64(Height-row), -1
	}
	var integral, area float64
	for j, t := range nodes {
		y := t0 + (t1-t0)*t
		mass := weights8[j] * math.Sin(Arc*(base+sign*y))
		area += mass
		for i, x := range nodes {
			integral += mass * weights8[i] * p.point(x0+(x1-x0)*x, y)
		}
	}
	return integral / area
}
