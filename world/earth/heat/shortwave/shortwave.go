// Package shortwave integrates a signed horizontal irradiance model over
// one interval. It does not define an atmosphere or a body heat capacity.
package shortwave

import (
	"errors"
	"math"
)

// Dose contains incident energy and energy weighted by linear cooling at the
// end of the interval, both in joules per square metre.
type Dose struct {
	IncidentJPerM2 float64
	RetainedJPerM2 float64
}

const maxSamples = 1 << 18

// Integrate integrates max(0, signed(t)) over t in [0, durationSeconds].
// The second result applies the additional weight exp(-coolingRate*(duration-t)).
// signed is in W/m²; curvatureBound must bound |signed”(t)| in W/m²/s² on
// the full interval, and coolingRate is in 1/s. Under that condition tolerance
// bounds the interpolation error of each integral in J/m², not floating-point
// error. The solver returns an error rather than a partial dose if it cannot
// refine within its numerical or sample limits. A zero-duration interval
// samples nothing. A zero cooling rate makes the two integrals equal.
func Integrate(durationSeconds, curvatureBound, tolerance, coolingRate float64, signed func(float64) float64) (Dose, error) {
	if !finite(durationSeconds) || durationSeconds < 0 || !finite(curvatureBound) || curvatureBound < 0 ||
		!finite(tolerance) || tolerance <= 0 || !finite(coolingRate) || coolingRate < 0 ||
		!finite(coolingRate*durationSeconds) || signed == nil {
		return Dose{}, errors.New("shortwave: invalid duration, curvature bound, tolerance, cooling rate or flux")
	}
	if durationSeconds == 0 {
		return Dose{}, nil
	}

	integration := integrator{end: durationSeconds, curvature: curvatureBound, cooling: coolingRate, signed: signed}
	first, err := integration.sample(0)
	if err != nil {
		return Dose{}, err
	}
	last, err := integration.sample(durationSeconds)
	if err != nil {
		return Dose{}, err
	}
	dose, err := integration.panel(0, durationSeconds, first, last, tolerance)
	if err != nil {
		return Dose{}, err
	}
	if !finite(dose.IncidentJPerM2) || !finite(dose.RetainedJPerM2) {
		return Dose{}, errors.New("shortwave: dose outside numerical range")
	}
	return dose, nil
}

type integrator struct {
	end, curvature, cooling float64
	signed                  func(float64) float64
	samples                 int
}

func (i *integrator) sample(second float64) (float64, error) {
	if i.samples == maxSamples {
		return 0, errors.New("shortwave: sample budget exhausted")
	}
	i.samples++
	value := i.signed(second)
	if !finite(value) {
		return 0, errors.New("shortwave: non-finite flux sample")
	}
	return value, nil
}

func (i *integrator) panel(left, right, first, last, tolerance float64) (Dose, error) {
	width := right - left
	bend := i.curvature * width * width
	// Chord error is bounded by M*(t-left)*(right-t)/2. Its maximum
	// bounds a hidden peak even when both endpoints are below the horizon.
	if math.Max(first, last)+bend/8 <= 0 {
		return Dose{}, nil
	}
	// Clipping is 1-Lipschitz and the cooling weight never exceeds one.
	// The integral of the pointwise chord error is M*width³/12.
	if bend*width/12 <= tolerance {
		return i.chord(left, right, first, last), nil
	}
	middle := left + width/2
	if middle == left || middle == right || tolerance/2 == 0 {
		return Dose{}, errors.New("shortwave: cannot refine to the requested tolerance")
	}
	value, err := i.sample(middle)
	if err != nil {
		return Dose{}, err
	}
	a, err := i.panel(left, middle, first, value, tolerance/2)
	if err != nil {
		return Dose{}, err
	}
	b, err := i.panel(middle, right, value, last, tolerance/2)
	if err != nil {
		return Dose{}, err
	}
	return Dose{a.IncidentJPerM2 + b.IncidentJPerM2, a.RetainedJPerM2 + b.RetainedJPerM2}, nil
}

func (i *integrator) chord(left, right, first, last float64) Dose {
	if first <= 0 && last <= 0 {
		return Dose{}
	}
	width, delay := right-left, i.end-right
	if first < 0 {
		width *= positiveFraction(last, -first)
		first = 0
	}
	if last < 0 {
		positiveWidth := width * positiveFraction(first, -last)
		delay += width - positiveWidth
		width = positiveWidth
		last = 0
	}
	incident := width * (first/2 + last/2)
	decay := math.Exp(-i.cooling * delay)
	x := i.cooling * width
	if x == 0 {
		return Dose{incident, decay * incident}
	}

	// Moments of exp(-x*u), u in [0,1] measured from the end of the
	// positive chord. The series avoids cancellation for short panels.
	zeroth := -math.Expm1(-x) / x
	var firstMoment float64
	if x < 1e-3 {
		firstMoment = 0.5 - x/3 + x*x/8 - x*x*x/30 + x*x*x*x/144
	} else {
		firstMoment = (zeroth - math.Exp(-x)) / x
	}
	retained := decay * (width * (first*firstMoment + last*(zeroth-firstMoment)))
	return Dose{incident, retained}
}

func positiveFraction(positive, belowZero float64) float64 {
	// Scaling avoids overflow for a tightly clipped chord across zero.
	scale := max(positive, belowZero)
	p, n := positive/scale, belowZero/scale
	return p / (p + n)
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
