package orbit

import (
	"errors"
	"math"
)

const (
	// Steps is the number of 100-Julian-year steps in the experiment.
	Steps = 210

	yearsPerStep = 100
	daysPerYear  = 365.25
	daysPerStep  = daysPerYear * yearsPerStep
	substeps     = 36526 // ≈1 day; the integer count lands on each century boundary.
)

const (
	sun = iota
	mercury
	venus
	earth
	mars
	jupiter
	saturn
	uranus
	neptune
	moon
	bodyCount
)

// Vec is a Cartesian vector in the fixed mean ecliptic and equinox of J2000.
type Vec [3]float64

func (v Vec) add(w Vec) Vec     { return Vec{v[0] + w[0], v[1] + w[1], v[2] + w[2]} }
func (v Vec) sub(w Vec) Vec     { return Vec{v[0] - w[0], v[1] - w[1], v[2] - w[2]} }
func (v Vec) mul(k float64) Vec { return Vec{v[0] * k, v[1] * k, v[2] * k} }
func (v Vec) dot(w Vec) float64 { return v[0]*w[0] + v[1]*w[1] + v[2]*w[2] }
func (v Vec) cross(w Vec) Vec {
	return Vec{v[1]*w[2] - v[2]*w[1], v[2]*w[0] - v[0]*w[2], v[0]*w[1] - v[1]*w[0]}
}
func (v Vec) norm() float64 { return math.Sqrt(v.dot(v)) }
func (v Vec) unit() Vec     { return v.mul(1 / v.norm()) }

// State contains the entire integrator state. Body order: Sun, Mercury, Venus,
// Earth, Mars system, Jupiter system, Saturn system, Uranus system, Neptune
// system, Moon. Positions and velocities are barycentric AU and AU/day.
// Spin is the unit vector toward Earth's north rotation pole.
type State struct {
	Step       int            `json:"step"`
	Positions  [bodyCount]Vec `json:"positions"`
	Velocities [bodyCount]Vec `json:"velocities"`
	Spin       Vec            `json:"spin"`
}

// InitialJulianDateTDB is the epoch of Initial. Day-scale runs start from
// exactly that same snapshot without using the century-step index as a clock.
const InitialJulianDateTDB = startJD

// IntegrateDay integrates a signed interval of at most one day. The caller
// chooses the substep count and keeps its own clock; Step is unchanged.
func IntegrateDay(s State, days float64, substeps int) (State, error) {
	if !s.valid() || !(math.Abs(days) <= 1) || substeps < 1 || substeps > 1440 {
		return State{}, errInvalidState
	}
	integrate(&s, days/float64(substeps), substeps)
	s.Spin = s.Spin.unit()
	if !s.valid() {
		return State{}, errInvalidState
	}
	return s, nil
}

// Result describes the Sun–Earth/Moon barycentre ellipse and Earth's pole
// at a ledger boundary, with short-period terms averaged after the start.
type Result struct {
	Eccentricity     float64 `json:"eccentricity"`
	ObliquityDeg     float64 `json:"obliquity_deg"`
	PerihelionDeg    float64 `json:"perihelion_deg"` // From the moving March equinox in [0, 360).
	SemiMajorAxisAU  float64 `json:"semi_major_axis_au"`
	YearsBeforeStart float64 `json:"years_before_start"`
	JulianDateTDB    float64 `json:"julian_date_tdb"`
}

var errInvalidState = errors.New("orbit: invalid state")
var errComplete = errors.New("orbit: integration already complete")

// Advance integrates 100 Julian years backward without mutating the input.
func Advance(s State) (State, error) { return advance(s, substeps) }

func advance(s State, count int) (State, error) {
	if !s.valid() {
		return s, errInvalidState
	}
	if s.Step == Steps {
		return s, errComplete
	}
	next := s
	integrate(&next, -daysPerStep/float64(count), count)
	next.Step++
	next.Spin = next.Spin.unit()
	if !next.valid() {
		return s, errInvalidState
	}
	return next, nil
}

func integrate(s *State, h float64, count int) {
	// Join adjacent half kicks: each drift has one kick before it and the
	// final half kick closes the century. Same order on every ledger replay.
	kick(s, h*yoshida[0]/2)
	for step := range count {
		for i, w := range yoshida {
			drift(s, h*w)
			if i+1 < len(yoshida) {
				kick(s, h*(w+yoshida[i+1])/2)
			}
		}
		if step+1 < count {
			kick(s, h*yoshida[0])
		}
	}
	kick(s, h*yoshida[0]/2)
}

func (s State) valid() bool {
	spinSquared := s.Spin.dot(s.Spin)
	if s.Step < 0 || s.Step > Steps || !(spinSquared > 0.999 && spinSquared < 1.001) {
		return false
	}
	for i, r := range s.Positions {
		if !(r.dot(r) < 1e8 && s.Velocities[i].dot(s.Velocities[i]) < 1) {
			return false
		}
		for j := range i {
			if r == s.Positions[j] {
				return false
			}
		}
	}
	return true
}

// Elements computes climatic elements about the Sun. The initial result is
// osculating; later ones use a centred 20-Julian-year mean to suppress short
// cycles without shifting the reported epoch or changing the ledger state.
func Elements(s State) Result {
	sum := sampleGeometry(s)
	if s.Step == 0 {
		return sum.result(s)
	}

	const (
		samplesPerSide = 120
		innerSteps     = 16
		h              = 10 * daysPerYear / (samplesPerSide * innerSteps)
	)
	for _, direction := range [...]float64{-1, 1} {
		local := s
		for i := 1; i <= samplesPerSide; i++ {
			integrate(&local, direction*h, innerSteps)
			g := sampleGeometry(local)
			if i == samplesPerSide {
				g = g.scaled(0.5) // Trapezoidal endpoint; centre is already counted.
			}
			sum.eccentricity = sum.eccentricity.add(g.eccentricity)
			sum.normal = sum.normal.add(g.normal)
			sum.spin = sum.spin.add(g.spin)
			sum.semiMajorAxis += g.semiMajorAxis
		}
	}
	return sum.scaled(1.0 / (2 * samplesPerSide)).result(s)
}

type orbitGeometry struct {
	eccentricity  Vec
	normal        Vec
	spin          Vec
	semiMajorAxis float64
}

func (g orbitGeometry) scaled(k float64) orbitGeometry {
	return orbitGeometry{g.eccentricity.mul(k), g.normal.mul(k), g.spin.mul(k), g.semiMajorAxis * k}
}

// Use the Earth–Moon barycentre to suppress the monthly position/velocity
// wobble. Average vectors rather than angles, which can wrap at 360°.
func sampleGeometry(s State) orbitGeometry {
	moonFraction := gm[moon] / (gm[earth] + gm[moon])
	p := s.Positions[earth].add(s.Positions[moon].sub(s.Positions[earth]).mul(moonFraction))
	v := s.Velocities[earth].add(s.Velocities[moon].sub(s.Velocities[earth]).mul(moonFraction))
	r := p.sub(s.Positions[sun])
	v = v.sub(s.Velocities[sun])
	mu := gm[sun] + gm[earth] + gm[moon]
	distance := r.norm()
	angular := r.cross(v)
	return orbitGeometry{
		eccentricity:  v.cross(angular).mul(1 / mu).sub(r.mul(1 / distance)),
		normal:        angular.unit(),
		spin:          s.Spin,
		semiMajorAxis: 1 / (2/distance - v.dot(v)/mu),
	}
}

// SunLongitudeOfDate gives the geometric Earth-to-Sun longitude relative to
// the instantaneous Earth–Moon orbital plane and the integrated pole. This
// diagnostic is not the Earth world's prescribed solar clock.
func SunLongitudeOfDate(s State) float64 {
	normal := sampleGeometry(s).normal
	equinox := s.Spin.cross(normal).unit()
	return longitude(s.Positions[sun].sub(s.Positions[earth]), equinox, normal)
}

func longitude(direction, equinox, normal Vec) float64 {
	angle := math.Atan2(direction.dot(normal.cross(equinox)), direction.dot(equinox)) / degrees
	if angle < 0 {
		angle += 360
	}
	return angle
}

func (g orbitGeometry) result(s State) Result {
	normal := g.normal.unit()
	equinox := g.spin.cross(normal).unit()
	return Result{
		Eccentricity:     g.eccentricity.norm(),
		ObliquityDeg:     math.Atan2(g.spin.cross(normal).norm(), g.spin.dot(normal)) / degrees,
		PerihelionDeg:    longitude(g.eccentricity, equinox, normal),
		SemiMajorAxisAU:  g.semiMajorAxis,
		YearsBeforeStart: float64(s.Step) * yearsPerStep,
		JulianDateTDB:    startJD - float64(s.Step)*daysPerStep,
	}
}
