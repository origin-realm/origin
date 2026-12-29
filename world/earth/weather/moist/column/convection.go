package column

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
)

const convectiveTimeS = 7200.0
const referenceRH = 0.7

type ConvectionResult struct {
	Mode                string // "none", "shallow", or "deep"
	FirstGuessDryingKG  float64
	FirstGuessHeatingJ  float64
	TopPa, CondensateKG float64
}

type convLevel struct {
	fraction                         float64 // participating pressure fraction
	mass, temp, refT, vapor, surplus float64
}

func (w *step) convection() {
	w.out.Convection.Mode = "none"
	ref := w.convectiveProfile()
	if len(ref) < 2 {
		return
	}
	var dryOut, warmIn float64
	for _, l := range ref {
		dryOut += l.fraction * l.surplus
		warmIn += l.fraction * l.mass * (l.refT - l.temp)
	}
	relax := w.dt / convectiveTimeS
	w.out.Convection.FirstGuessDryingKG = dryOut * relax
	w.out.Convection.FirstGuessHeatingJ = warmIn * relax * CPDry
	if warmIn <= 0 {
		return
	}
	shallow := dryOut <= 0
	if shallow {
		ref = shallower(ref)
		if len(ref) == 0 {
			return
		}
		w.out.Convection.Mode = "shallow"
	} else {
		w.out.Convection.Mode = "deep"
	}
	for i := len(ref) - 1; i >= 0; i-- {
		if ref[i].fraction > 0 {
			l := w.state.Layers[i]
			w.out.Convection.TopPa = l.BottomPa - float64(ref[i].fraction*(l.BottomPa-l.TopPa))
			break
		}
	}
	w.relaxConvection(ref, shallow)
}

func (w *step) convectiveProfile() []convLevel {
	layers := w.state.Layers
	ref := make([]convLevel, 0, len(layers))
	t := w.airT(0)
	r := w.real[cell(0, air)].WaterKG / float64(layers[0].DryKG)
	if r == 0 {
		return nil
	}
	p := layers[0].PressurePa
	buoyant := false
	prevBuoyancy := 0.0
	limit := -1.0
	for i, l := range layers {
		prevP := p
		if i > 0 {
			p = l.PressurePa
			t, r = liftParcel(t, r, prevP, p)
		}
		a := w.real[cell(i, air)]
		dry := float64(l.DryKG)
		temp := w.airT(i)
		b := virtualT(t, r) - virtualT(temp, a.WaterKG/dry)
		qRef := referenceRH * vaporSpecific(saturationRatio(t, p, false))
		mass := dry + a.WaterKG
		ref = append(ref, convLevel{1, mass, temp, t, a.WaterKG, a.WaterKG - mass*qRef})
		if b > 0 {
			buoyant = true
		} else if buoyant {
			limit = prevP + (p-prevP)*prevBuoyancy/(prevBuoyancy-b)
			break
		}
		prevBuoyancy = b
	}
	if !buoyant {
		return nil
	}
	if limit >= 0 {
		for i := len(ref) - 2; i < len(ref); i++ {
			l := layers[i]
			ref[i].fraction = math.Max(0, math.Min(1, (l.BottomPa-limit)/(l.BottomPa-l.TopPa)))
		}
	}
	return ref
}

// shallower finds the deepest zero of the vapor integral (Eq. 7), allowing
// the upper active layer to be a pressure fraction. Eq. 10–15 describe an
// alternative scheme, not another adjustment to apply after Eq. 7–9.
func shallower(ref []convLevel) []convLevel {
	sum := 0.0
	last, cut := -1, 0.0
	for i, l := range ref {
		next := sum + l.fraction*l.surplus
		if sum > 0 && next <= 0 {
			last, cut = i, -sum/l.surplus
		}
		sum = next
	}
	if last < 0 {
		return nil
	}
	ref[last].fraction = cut
	return ref[:last+1]
}

func (w *step) relaxConvection(ref []convLevel, shallow bool) {
	relax := w.dt / convectiveTimeS
	var net, donors float64
	for _, l := range ref {
		s := float64(relax*l.fraction) * l.surplus
		net += s
		donors += math.Max(0, s)
	}
	if shallow {
		net = 0 // Eq. 7 fixes this physical boundary condition.
	}
	sediment := make([]float64, len(ref))
	phase := make([]int, len(ref))
	targetBase := make([]float64, len(ref))
	var hDelta, capacity float64
	for i, l := range ref {
		active := relax * l.fraction
		targetBase[i] = l.temp + float64(active*(l.refT-l.temp))
		vapor := l.vapor - float64(active*l.surplus)
		dry := float64(w.state.Layers[i].DryKG)
		hDelta += airEnthalpy(dry, vapor, targetBase[i]) - w.real[cell(i, air)].HeatJ
		c := airCapacity(dry, vapor)
		phase[i] = convRain
		if targetBase[i] < T0 {
			phase[i] = convSnow
		}
		if net > 0 && l.surplus > 0 {
			sediment[i] = float64(active*l.surplus) * (net / donors)
			isSnow := phase[i] == convSnow
			hDelta += sediment[i] * condensateH(targetBase[i], isSnow)
			if isSnow {
				c += sediment[i] * CPIce
			} else {
				c += sediment[i] * CPLiquid
			}
		}
		capacity += active * c
	}
	if capacity <= 0 {
		return
	}
	shift := -hDelta / capacity
	var qPrefix, hPrefix, hScale float64
	last := len(ref) - 1
	flux := make([]float64, last)
	for i, l := range ref {
		active := relax * l.fraction
		temp := targetBase[i] + float64(active*shift)
		isSnow := phase[i] == convSnow
		kg, h := sediment[i], sediment[i]*condensateH(temp, isSnow)
		w.out.Convection.CondensateKG += kg
		drying := float64(active * l.surplus)
		targetV := l.vapor - drying
		dv := drying - kg
		dh := w.real[cell(i, air)].HeatJ - airEnthalpy(float64(w.state.Layers[i].DryKG), targetV, temp) - h
		qPrefix += dv
		hPrefix += dh
		hScale += math.Abs(w.real[cell(i, air)].HeatJ) + math.Abs(h)
		w.move("convective-condensate", cell(i, air), cell(i, phase[i]), kg, h, true, false)
		if i < last {
			flux[i] = qPrefix
			w.move("convective-enthalpy", cell(i, air), cell(i+1, air), 0, hPrefix, false, false)
			// The next level sees this interface payment in its inventory.
			hPrefix = 0
		}
	}
	qTol := 32 * (math.Nextafter(donors+1, math.Inf(1)) - (donors + 1))
	hTol := 32 * (math.Nextafter(hScale+1, math.Inf(1)) - (hScale + 1))
	if math.Abs(qPrefix) > qTol || math.Abs(hPrefix) > hTol {
		w.err = fmt.Errorf("convective adjustment targets do not close: %.17g kg %.17g J", qPrefix, hPrefix)
		return
	}
	w.routeVapor("convective-vapor", flux, nil, false)
}

func liftParcel(t, r, p0, p1 float64) (float64, float64) {
	logP0, logP1 := nearest.Log(p0), nearest.Log(p1)
	steps := max(1, int(math.Ceil((logP0-logP1)/0.02)))
	step := (logP1 - logP0) / float64(steps)
	for i := 0; i < steps; i++ {
		start := logP0 + float64(float64(i)*step)
		nextP := nearest.Exp(start + step)
		dryT := t * nearest.Exp(float64((Rd/CPDry)*step))
		if saturationRatio(dryT, nextP, false) >= r {
			t = dryT
			continue
		}
		// Locate dry LCL within the pressure substep before integrating moist
		// ascent. Once saturated, condensed water leaves the parcel.
		end := start + step
		if r < saturationRatio(t, nearest.Exp(start), false) {
			lo, hi := end, start
			for j := 0; j < 24; j++ {
				m := (lo + hi) * 0.5
				testT := t * nearest.Exp(float64((Rd/CPDry)*(m-start)))
				if saturationRatio(testT, nearest.Exp(m), false) < r {
					lo = m
				} else {
					hi = m
				}
			}
			t *= nearest.Exp(float64((Rd / CPDry) * (hi - start)))
			start = hi
		}
		ds := end - start
		m := start + 0.5*ds
		dt := moistSlope(t, nearest.Exp(start))
		t += float64(ds * moistSlope(t+float64(0.5*ds*dt), nearest.Exp(m)))
		r = math.Min(r, saturationRatio(t, nextP, false))
	}
	return t, r
}

func moistSlope(t, p float64) float64 {
	r := saturationRatio(t, p, false)
	l := vaporH(t) - condensateH(t, false)
	drdt := (saturationRatio(t+0.01, p, false) - saturationRatio(t-0.01, p, false)) / 0.02
	drdlogP := -r * (1 + r/(Rd/Rv))
	return (float64((Rd+Rv*r)*t) - float64(l*drdlogP)) / (airCapacity(1, r) + float64(l*drdt))
}
