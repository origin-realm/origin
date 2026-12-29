package column

import (
	"fmt"
	"math"
	"strconv"

	"github.com/origin-realm/origin/seshat/nearest"
	"github.com/origin-realm/origin/seshat/whole"
)

type Options struct {
	Convection, Condensation, Fallout, InstantFall bool
	BoundaryLayer, SurfaceExchange                 bool
	GrayAquaplanet                                 *GrayForcing
}

// Receipt identifies a process, its two accounts, and the exact interval.
// Negative heat means the joules flow against the stated water direction.
type Receipt struct {
	Process, From, To string
	StartS, EndS      int64
	WaterKG           int64
	HeatJ             whole.WideJ
	PhysicalWaterKG   float64
	PhysicalHeatJ     float64
}

type Physical struct {
	WaterKG, HeatJ float64
}

type LayerResult struct {
	TemperatureK, VaporKG, AirHeatJ, RelativeHumidity float64
}

type Report struct {
	Before, After                  Physical // total of atmosphere, surface and exterior
	AirBefore, AirAfter            Physical // atmosphere including in-flight water
	WaterResidualKG, HeatResidualJ float64
	IntegerWaterResidualKG         int64
	IntegerHeatResidualJ           whole.WideJ
	RoundingLimitedKG              int64
	Rain, Snow, Convective         Stock
	PhysicalRain, PhysicalSnow     Physical
	PhysicalConvective             Physical
	Receipts                       []Receipt
	Layers                         []LayerResult
	Convection                     ConvectionResult
	SurfaceFlux                    SurfaceFlux
	Radiation                      GrayFlux
}

const (
	air = iota
	rain
	snow
	convRain
	convSnow
	perLayer
)

func cell(i, phase int) int { return i*perLayer + phase }

type step struct {
	state State
	real  []Physical
	exact []*Stock
	names []string
	dt    float64
	out   Report
	err   error
}

// Step advances an isolated column without mutating its input on success or
// failure. Use an independently filled state for each column and each grid.
func Step(s State, seconds int64, options Options) (State, Report, error) {
	if err := s.validate(); err != nil {
		return State{}, Report{}, err
	}
	if seconds <= 0 || seconds > 3600 || s.ElapsedS > math.MaxInt64-seconds {
		return State{}, Report{}, fmt.Errorf("invalid physics interval %d s", seconds)
	}
	work := newStep(s, seconds)
	start, err := work.total()
	if err != nil {
		return State{}, Report{}, err
	}
	n := work.ground()
	work.out.Before = totalPhysical(work.real)
	work.out.AirBefore = totalPhysical(work.real[:n])
	if options.SurfaceExchange || options.BoundaryLayer {
		work.boundary(options.SurfaceExchange, options.BoundaryLayer)
	}
	if options.GrayAquaplanet != nil {
		work.gray(*options.GrayAquaplanet)
	}
	if options.Convection {
		work.convection()
	}
	if options.Condensation {
		work.adjust()
	}
	if options.Fallout {
		work.fallout(options.InstantFall)
	}
	if options.SurfaceExchange || options.GrayAquaplanet != nil {
		work.restoreSkin()
	}
	if work.err != nil {
		return State{}, Report{}, work.err
	}
	end, err := work.total()
	if err != nil {
		return State{}, Report{}, err
	}
	out := &work.out
	out.After = totalPhysical(work.real)
	out.AirAfter = totalPhysical(work.real[:n])
	out.Layers = make([]LayerResult, len(s.Layers))
	for i, l := range s.Layers {
		a := work.real[cell(i, air)]
		temp := work.airT(i)
		dry := float64(l.DryKG)
		ratio := a.WaterKG / dry
		vaporPressure := l.PressurePa * ratio / (Rd/Rv + ratio)
		rh := vaporPressure / SaturationPressurePa(temp, temp < T0)
		if !supportedT(temp) || !finite(rh) || a.WaterKG < 0 {
			return State{}, Report{}, fmt.Errorf("invalid physical end state at layer %d", i)
		}
		out.Layers[i] = LayerResult{temp, a.WaterKG, a.HeatJ, rh}
	}
	out.WaterResidualKG = out.After.WaterKG - out.Before.WaterKG
	out.HeatResidualJ = out.After.HeatJ - out.Before.HeatJ
	out.IntegerWaterResidualKG = end.WaterKG - start.WaterKG
	out.IntegerHeatResidualJ, err = whole.SubtractWideJ(end.HeatJ, start.HeatJ)
	if err != nil || out.IntegerWaterResidualKG != 0 || out.IntegerHeatResidualJ != (whole.WideJ{}) {
		return State{}, Report{}, fmt.Errorf("whole-unit column budget did not close")
	}
	if !finite(out.WaterResidualKG) || !finite(out.HeatResidualJ) ||
		math.Abs(out.WaterResidualKG) > inventoryTolerance(work.real, out.Before.WaterKG, false) ||
		math.Abs(out.HeatResidualJ) > inventoryTolerance(work.real, out.Before.HeatJ, true) {
		return State{}, Report{}, fmt.Errorf("physical budget did not close: %g kg, %g J", out.WaterResidualKG, out.HeatResidualJ)
	}
	work.state.ElapsedS += seconds
	if err := work.state.validate(); err != nil {
		return State{}, Report{}, err
	}
	return work.state, *out, nil
}

func newStep(original State, seconds int64) *step {
	w := &step{state: original.clone(), dt: float64(seconds)}
	for i := range w.state.Layers {
		l := &w.state.Layers[i]
		w.exact = append(w.exact, &l.Air, &l.Rain, &l.Snow, &l.ConvRain, &l.ConvSnow)
		for _, name := range []string{"air", "rain", "snow", "convective-rain", "convective-snow"} {
			w.names = append(w.names, "layer/"+strconv.Itoa(i)+"/"+name)
		}
	}
	w.exact = append(w.exact, &w.state.Ground.Liquid, &w.state.Ground.Ice, &w.state.Exterior)
	w.names = append(w.names, "surface/liquid", "surface/ice", "exterior")
	for _, a := range w.exact {
		w.real = append(w.real, Physical{float64(a.WaterKG), joules(a.HeatJ)})
	}
	return w
}

func (w *step) ground() int { return len(w.state.Layers) * perLayer }
func (w *step) ext() int    { return w.ground() + 2 }

func (w *step) airT(i int) float64 {
	a := w.real[cell(i, air)]
	return airTemperature(float64(w.state.Layers[i].DryKG), a.WaterKG, a.HeatJ)
}

// Sum with compensation so a large receiving reservoir cannot mask all small
// layer changes. Integer sums separately read the actual ending stocks.
func totalPhysical(a []Physical) Physical {
	var total, carry Physical
	for _, p := range a {
		w, h := p.WaterKG-carry.WaterKG, p.HeatJ-carry.HeatJ
		nw, nh := total.WaterKG+w, total.HeatJ+h
		carry = Physical{(nw - total.WaterKG) - w, (nh - total.HeatJ) - h}
		total = Physical{nw, nh}
	}
	return total
}

func inventoryTolerance(a []Physical, initial float64, heat bool) float64 {
	scale := math.Max(1, math.Abs(initial))
	for _, x := range a {
		part := x.WaterKG
		if heat {
			part = x.HeatJ
		}
		scale += math.Abs(part)
	}
	return 16 * (math.Nextafter(scale, math.Inf(1)) - scale)
}

func (w *step) total() (Stock, error) {
	var sum Stock
	for _, a := range w.exact {
		if a.WaterKG < 0 || a.WaterKG > math.MaxInt64-sum.WaterKG {
			return Stock{}, fmt.Errorf("column water out of range")
		}
		sum.WaterKG += a.WaterKG
		var err error
		sum.HeatJ, err = whole.AddWideJ(sum.HeatJ, a.HeatJ)
		if err != nil {
			return Stock{}, err
		}
	}
	return sum, nil
}

func (w *step) fraction(key string, proposed float64) (float64, float64) {
	units, fraction := math.Modf(proposed)
	shift, remainder := math.Modf(fraction + w.state.Remainder[key])
	if remainder == 0 {
		delete(w.state.Remainder, key)
	} else {
		w.state.Remainder[key] = remainder
	}
	return units, shift
}

// move is the only way to change stocks. Thermal-only postings use kg=0.
// Carried heat uses the physically computed J/kg on the actually paid integer
// kg, so an unmaterialized fraction of a kg does not transfer its latent heat.
// A fully drained rain/snow pool pays its remaining stored joules exactly.
func (w *step) move(process string, from, to int, kg, heat float64, carried, drain bool) Receipt {
	return w.post(process, from, to, kg, heat, carried, drain, nil)
}

func (w *step) post(process string, from, to int, kg, heat float64, carried, drain bool, exactJ *whole.WideJ) Receipt {
	if w.err != nil || (kg == 0 && heat == 0 && !drain && exactJ == nil) {
		return Receipt{}
	}
	src := &w.real[from]
	dst := &w.real[to]
	if from == to || !finite(kg) || !finite(heat) || kg < 0 || kg >= 0x1p53 ||
		kg > src.WaterKG+4*(math.Nextafter(src.WaterKG, math.Inf(1))-src.WaterKG) {
		w.err = fmt.Errorf("%s: invalid physical payment %s -> %s: %.17g kg from %.17g", process, w.names[from], w.names[to], kg, src.WaterKG)
		return Receipt{}
	}
	f, t := w.exact[from], w.exact[to]
	key := process + ":" + w.names[from] + ">" + w.names[to]
	deferred := w.state.DeferredWaterKG[key]
	paidKG := f.WaterKG
	if drain {
		deferred = max(0, deferred-paidKG)
	} else {
		k, offset := w.fraction(key+"/kg", kg)
		current := int64(k) + int64(offset)
		if current < 0 || current > math.MaxInt64-deferred {
			w.err = fmt.Errorf("%s: water payment out of range", key)
			return Receipt{}
		}
		owed := current + deferred
		paidKG = min(owed, f.WaterKG)
		deferred = owed - paidKG
	}
	if deferred == 0 {
		delete(w.state.DeferredWaterKG, key)
	} else {
		if deferred > math.MaxInt64-w.out.RoundingLimitedKG {
			w.err = fmt.Errorf("%s: deferred water total out of range", key)
			return Receipt{}
		}
		w.out.RoundingLimitedKG += deferred
		if w.state.DeferredWaterKG == nil {
			w.state.DeferredWaterKG = make(map[string]int64)
		}
		w.state.DeferredWaterKG[key] = deferred
	}
	if paidKG > math.MaxInt64-t.WaterKG {
		w.err = fmt.Errorf("%s: water receiver out of range", key)
		return Receipt{}
	}
	var paidJ whole.WideJ
	var err error
	if exactJ != nil {
		paidJ = *exactJ
	} else if drain || (carried && from < w.ground() && from%perLayer != air && paidKG > 0 && paidKG == f.WaterKG) {
		paidJ = f.HeatJ
	} else {
		proposedJ, productTail := heat, 0.0
		if carried && kg > 0 {
			perKG := heat / kg
			proposedJ = perKG * float64(paidKG)
			productTail = nearest.FMA(perKG, float64(paidKG), -proposedJ)
		}
		integer, fraction := math.Modf(proposedJ)
		shift, rest := math.Modf(fraction + productTail + w.state.Remainder[key+"/J"])
		if rest == 0 {
			delete(w.state.Remainder, key+"/J")
		} else {
			w.state.Remainder[key+"/J"] = rest
		}
		paidJ, err = roundedWide(integer)
		if err == nil {
			paidJ, err = whole.AddWideJ(paidJ, whole.WideJFromInt64(int64(shift)))
		}
	}
	if err == nil {
		f.HeatJ, err = whole.SubtractWideJ(f.HeatJ, paidJ)
	}
	if err == nil {
		t.HeatJ, err = whole.AddWideJ(t.HeatJ, paidJ)
	}
	if err != nil {
		w.err = fmt.Errorf("%s: %w", key, err)
		return Receipt{}
	}
	f.WaterKG -= paidKG
	t.WaterKG += paidKG
	src.WaterKG -= kg
	dst.WaterKG += kg
	src.HeatJ -= heat
	dst.HeatJ += heat
	if drain {
		src.WaterKG, src.HeatJ = 0, 0
	}
	row := Receipt{process, w.names[from], w.names[to], w.state.ElapsedS,
		w.state.ElapsedS + int64(w.dt), paidKG, paidJ, kg, heat}
	w.out.Receipts = append(w.out.Receipts, row)
	return row
}

func (w *step) adjust() {
	for i, l := range w.state.Layers {
		id := cell(i, air)
		a := w.real[id]
		temp, liquid, solid := condensation(float64(l.DryKG), a.WaterKG, a.HeatJ, l.PressurePa)
		w.move("condensation-liquid", id, cell(i, rain), liquid, liquid*condensateH(temp, false), true, false)
		w.move("condensation-ice", id, cell(i, snow), solid, solid*condensateH(temp, true), true, false)
	}
}
