package column

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/seshat/whole"
)

func (w *step) fallout(instant bool) {
	for i := len(w.state.Layers) - 1; i >= 0; i-- {
		w.melt(i, snow, rain)
		w.melt(i, convSnow, convRain)
		for _, phase := range []int{rain, convRain, snow, convSnow} {
			w.reevaporate(i, phase)
			w.fall(i, phase, instant)
		}
	}
}

func (w *step) melt(i, solid, liquid int) {
	from, to := cell(i, solid), cell(i, liquid)
	s := w.real[from]
	if s.WaterKG <= 0 || s.HeatJ >= 0 {
		return
	}
	l := w.state.Layers[i]
	a := w.real[cell(i, air)]
	available := a.HeatJ - airEnthalpy(float64(l.DryKG), a.WaterKG, T0)
	if available <= 0 {
		return
	}
	cold := s.HeatJ / s.WaterKG
	m := math.Min(s.WaterKG, available/-cold)
	drain := m == s.WaterKG
	h := m * cold
	if drain {
		h = s.HeatJ
	}
	phased := w.move("snow-to-liquid", from, to, m, h, true, drain)
	heat, err := whole.NegateWideJ(phased.HeatJ)
	if err != nil {
		w.err = err
		return
	}
	w.post("snow-melt-heat", cell(i, air), to, 0, -h, false, false, &heat)
}

func (w *step) reevaporate(i, phase int) {
	id := cell(i, phase)
	pool := w.real[id]
	if pool.WaterKG <= 0 {
		return
	}
	l := w.state.Layers[i]
	a := w.real[cell(i, air)]
	kg := evaporation(float64(l.DryKG), a.WaterKG, a.HeatJ, l.PressurePa,
		pool.WaterKG, pool.HeatJ/pool.WaterKG, phase == snow || phase == convSnow)
	h := float64(kg * (pool.HeatJ / pool.WaterKG))
	drain := kg == pool.WaterKG
	if drain {
		h = pool.HeatJ
	}
	w.move("reevaporation", id, cell(i, air), kg, h, true, drain)
}

func (w *step) fall(i, phase int, instant bool) {
	id := cell(i, phase)
	pool := w.real[id]
	if pool.WaterKG <= 0 {
		return
	}
	isSnow := phase == snow || phase == convSnow
	speed := 5.0 // m/s, prescribed bulk speeds in the finite-fall variant
	if isSnow {
		speed = 1
	}
	l := w.state.Layers[i]
	path := speed * w.dt
	through := path / ((l.TopM - l.BottomM) + path)
	if instant {
		through = 1
	}
	to := w.ground()
	if i > 0 {
		to = cell(i-1, phase)
	} else if isSnow {
		to++
	}
	r := w.move("fall", id, to, pool.WaterKG*through, pool.HeatJ*through, true, instant)
	if i != 0 {
		return
	}
	if isSnow {
		w.recordLanding(&w.out.Snow, &w.out.PhysicalSnow, r)
	} else {
		w.recordLanding(&w.out.Rain, &w.out.PhysicalRain, r)
	}
	if phase == convRain || phase == convSnow {
		w.recordLanding(&w.out.Convective, &w.out.PhysicalConvective, r)
	}
}

func (w *step) recordLanding(stock *Stock, physical *Physical, r Receipt) {
	if w.err != nil {
		return
	}
	if r.WaterKG > math.MaxInt64-stock.WaterKG {
		w.err = fmt.Errorf("landed precipitation overflow")
		return
	}
	stock.WaterKG += r.WaterKG
	var err error
	stock.HeatJ, err = whole.AddWideJ(stock.HeatJ, r.HeatJ)
	if err != nil {
		w.err = err
	}
	physical.WaterKG += r.PhysicalWaterKG
	physical.HeatJ += r.PhysicalHeatJ
}
