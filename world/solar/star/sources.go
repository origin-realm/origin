package star

import (
	"math"
	"sort"
)

// Sources holds the flux at 1 au generated interior to each mass face.
// Steady CN makes two neutrinos per cycle. It does not model ON or
// the non-equilibrium 13N excess; it is NOT the total CNO network.
type Sources struct {
	Radius [cells + 1]float64
	Flux   [cells + 1][5]float64 // pp, pep, Be7, B8, combined CN
}

func (s *State) Sources() *Sources {
	var out Sources
	r := math.Exp(s.Grid[cells-1].F[0])
	for i, cell := range s.Grid {
		out.Radius[i+1] = math.Exp(cell.F[0]) / r
		a := s.ratesAt(i)
		f := dm(i) / (4 * pi * au * au)
		for k, v := range [...]float64{a.pp, a.pep, a.be, a.boron, 2 * a.cnCount} {
			out.Flux[i+1][k] = out.Flux[i][k] + v*f
		}
	}
	return &out
}

func (s *Sources) Total() [5]float64 { return s.Flux[cells] }

// Radius is in stellar radii. Within each shell the mass and source
// density are constant, so interpolate the cumulative count in volume.
func (s *Sources) Fraction(r float64, k int) float64 {
	if s.Flux[cells][k] <= 0 || r <= 0 {
		return 0
	}
	if r >= 1 {
		return 1
	}
	j := sort.SearchFloat64s(s.Radius[:], r)
	a, b := s.Radius[j-1], s.Radius[j]
	u := (r*r*r - a*a*a) / (b*b*b - a*a*a)
	lo, hi := s.Flux[j-1][k], s.Flux[j][k]
	return (lo + u*(hi-lo)) / s.Flux[cells][k]
}
