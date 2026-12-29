package column

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
	"github.com/origin-realm/origin/seshat/whole"
)

type SurfaceFlux struct {
	Drag, StressEastPa, StressNorthPa float64 // stress on air
	SensibleWPerM2, VaporKGPerM2S     float64 // positive into air
	PhaseWPerM2                       float64 // latent part of the vapor enthalpy, diagnostic
	BoundaryDepthM                    float64
	PinnedHeatJ                       float64 // external energy; not used to close air residual
}

func virtualStatic(t, ratio, z float64) float64 {
	return float64(CPDry*virtualT(t, ratio)) + float64(Gravity*z)
}

func richardson(z, lower, upper, speed2 float64) float64 {
	if upper <= lower {
		return 0
	}
	if speed2 == 0 {
		return math.Inf(1)
	}
	return float64(Gravity*z) * (upper - lower) / (lower * speed2)
}

func (w *step) boundary(exchange, mix bool) {
	ground := w.state.Ground
	l := w.state.Layers[0]
	airT := w.airT(0)
	r := w.real[cell(0, air)].WaterKG / float64(l.DryKG)
	v0 := virtualStatic(airT, r, l.HeightM)
	speed2 := float64(l.U*l.U) + float64(l.V*l.V)
	speed := nearest.Sqrt(speed2)
	roughness := ground.RoughnessM
	ri := 0.0
	if ground.Kind != "closed" {
		rs := saturationRatio(ground.SkinK, l.BottomPa, ground.Kind == "ice")
		if !finite(rs) {
			w.err = fmt.Errorf("surface saturation pressure is at or above surface pressure")
			return
		}
		ri = richardson(l.HeightM, virtualStatic(ground.SkinK, rs, 0), v0, speed2)
	} else {
		roughness = math.Min(3.21e-5, l.HeightM/10)
	}
	if ri >= 1 || speed == 0 {
		return
	}
	logZ := nearest.Log(l.HeightM / roughness)
	drag := 0.4 * (1 - ri) / logZ
	drag *= drag
	w.out.SurfaceFlux.Drag = drag
	if exchange && ground.Kind != "closed" {
		w.surfaceExchange(airT, r, drag, speed)
	}
	if mix && len(w.state.Layers) > 1 {
		w.mixBoundary(v0, ri, logZ, drag, speed)
	}
}

func (w *step) surfaceExchange(airT, r, drag, speed float64) {
	l := &w.state.Layers[0]
	ground := w.state.Ground
	ice := ground.Kind == "ice"
	stock := w.ground()
	if ice {
		stock++
	}
	// The same exchange velocity acts on momentum, potential temperature
	// and dry-basis humidity. Backward Euler makes a very thin first layer
	// relax toward the skin values instead of overshooting them.
	density := l.PressurePa / (airT * (Rd + Rv*r))
	conductance := density * drag * speed
	exposure := (conductance * w.state.AreaM2) * w.dt
	b := exposure / float64(l.DryKG)
	f := b / (1 + b)
	rs := saturationRatio(ground.SkinK, l.BottomPa, ice)
	if !finite(rs) {
		w.err = fmt.Errorf("surface saturation pressure is at or above surface pressure")
		return
	}
	request := float64(l.DryKG) * f * (rs - r)
	phase := Lv
	if ice {
		phase += Lf
	}
	m := request
	if m >= 0 {
		m = math.Min(m, w.real[stock].WaterKG)
		w.move("surface-vapor", stock, cell(0, air), m, m*vaporH(ground.SkinK), true, false)
	} else {
		m = -math.Min(-m, w.real[cell(0, air)].WaterKG)
		w.move("surface-deposition", cell(0, air), stock, -m, -m*vaporH(airT), true, false)
	}
	tSkinAtCenter := ground.SkinK * nearest.Pow(l.PressurePa/l.BottomPa, Rd/CPDry)
	sensible := CPDry * float64(l.DryKG) * f * (tSkinAtCenter - airT)
	w.move("surface-sensible", stock, cell(0, air), 0, sensible, false, false)
	scale := w.state.AreaM2 * w.dt
	w.out.SurfaceFlux.SensibleWPerM2 = sensible / scale
	w.out.SurfaceFlux.VaporKGPerM2S = m / scale
	w.out.SurfaceFlux.PhaseWPerM2 = m * phase / scale
	stressPerSpeed := f * float64(l.DryKG) / scale
	w.out.SurfaceFlux.StressEastPa = -l.U * stressPerSpeed
	w.out.SurfaceFlux.StressNorthPa = -l.V * stressPerSpeed
	l.U *= 1 - f
	l.V *= 1 - f
}

func (w *step) mixBoundary(v0, ri, logZ, drag, speed float64) {
	layers := w.state.Layers
	n := len(layers)
	depth := layers[n-1].TopM
	priorRI, priorZ := 0.0, layers[0].HeightM
	for i := 1; i < n; i++ {
		l := layers[i]
		ratio := w.real[cell(i, air)].WaterKG / float64(l.DryKG)
		current := richardson(l.HeightM, v0, virtualStatic(w.airT(i), ratio, l.HeightM),
			float64(l.U*l.U)+float64(l.V*l.V))
		if current >= 1 {
			depth = priorZ + (l.HeightM-priorZ)*(1-priorRI)/(current-priorRI)
			break
		}
		priorRI, priorZ = current, l.HeightM
	}
	w.out.SurfaceFlux.BoundaryDepthM = depth
	scalar := speed * nearest.Sqrt(drag) * 0.4 / (1 + ri*logZ/(1-ri))
	fb := 0.1 * depth
	g := make([]float64, n-1)
	mass := make([]float64, n)
	ratio, dryStatic, u, v := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	for i, l := range layers {
		mass[i] = float64(l.DryKG)
		ratio[i] = w.real[cell(i, air)].WaterKG / mass[i]
		dryStatic[i] = float64(CPDry*w.airT(i)) + float64(Gravity*l.HeightM)
		u[i], v[i] = l.U, l.V
		if i == n-1 || l.TopM >= depth {
			continue
		}
		k := scalar * l.TopM
		if l.TopM > fb {
			shape := (depth - l.TopM) / (depth - fb)
			k = float64(k*shape) * shape
		}
		upper := layers[i+1]
		distance := upper.HeightM - l.HeightM
		density := (mass[i] + float64(upper.DryKG)) / (w.state.AreaM2 * (upper.TopM - l.BottomM))
		g[i] = density * w.state.AreaM2 * k * w.dt / distance
	}
	newR := diffuse(mass, g, ratio)
	newS := diffuse(mass, g, dryStatic)
	newU, newV := diffuse(mass, g, u), diffuse(mass, g, v)
	flux := make([]float64, len(g))
	temp := make([]float64, n)
	for i := range temp {
		temp[i] = w.airT(i)
	}
	for i, coupling := range g {
		flux[i] = coupling * (newR[i] - newR[i+1])
		q := coupling * (newS[i] - newS[i+1])
		w.move("boundary-sensible", cell(i, air), cell(i+1, air), 0, q, false, false)
	}
	w.routeVapor("boundary-vapor", flux, temp, true)
	for i := range layers {
		layers[i].U, layers[i].V = newU[i], newV[i]
	}
}

// diffuse solves a backward-Euler tridiagonal system with no end flux.
// The elimination uses remaining conductance, avoiding subtraction of nearly
// equal diagonal terms in the thin-layer limit.
func diffuse(mass, coupling, initial []float64) []float64 {
	n := len(mass)
	forward, weight := make([]float64, n), make([]float64, n)
	through := 0.0
	for i := 0; i < n; i++ {
		left := mass[i] + through
		rhs := float64(mass[i] * initial[i])
		if i > 0 {
			rhs += float64(through * forward[i-1])
		}
		forward[i] = rhs / left
		if i+1 < n {
			right := coupling[i]
			weight[i] = right / (left + right)
			through = left * weight[i]
		}
	}
	for i := n - 2; i >= 0; i-- {
		forward[i] = float64((1-weight[i])*forward[i]) + float64(weight[i]*forward[i+1])
	}
	return forward
}

// routeVapor posts downward chains before upward chains, in donor-first
// order within each chain. A vapor edge has exactly one direction.
func (w *step) routeVapor(process string, flux, upstreamTemp []float64, carryHeat bool) {
	transfer := func(from, to int, kg float64) {
		heat := 0.0
		if carryHeat {
			heat = kg * vaporH(upstreamTemp[from])
		}
		w.move(process, cell(from, air), cell(to, air), kg, heat, carryHeat, false)
	}
	for i := len(flux) - 1; i >= 0; i-- {
		if flux[i] < 0 {
			transfer(i+1, i, -flux[i])
		}
	}
	for i, kg := range flux {
		if kg > 0 {
			transfer(i, i+1, kg)
		}
	}
}

func (w *step) restoreSkin() {
	ground := w.state.Ground
	if ground.Kind != "ocean" && ground.Kind != "ice" {
		return
	}
	// Count only turbulent/radiative exchange over a fixed-temperature skin.
	// Landing receipts remain in ground enthalpy (including snow at an ocean).
	var physical float64
	var exact whole.WideJ
	for _, r := range w.out.Receipts {
		var sign float64
		switch r.Process {
		case "surface-vapor", "surface-deposition", "surface-sensible", "gray-longwave", "gray-shortwave":
			if r.From == "surface/liquid" || r.From == "surface/ice" {
				sign++
			}
			if r.To == "surface/liquid" || r.To == "surface/ice" {
				sign--
			}
		}
		if sign == 0 {
			continue
		}
		physical += sign * r.PhysicalHeatJ
		var err error
		if sign > 0 {
			exact, err = whole.AddWideJ(exact, r.HeatJ)
		} else {
			exact, err = whole.SubtractWideJ(exact, r.HeatJ)
		}
		if err != nil {
			w.err = err
			return
		}
	}
	// Separate the change in sensible/fusion enthalpy carried by the surface
	// water itself from the energy needed to keep its temperature pinned.
	for _, r := range w.out.Receipts {
		if r.Process != "surface-vapor" && r.Process != "surface-deposition" {
			continue
		}
		sign := 1.0
		if r.Process == "surface-deposition" {
			sign = -1
		}
		specific := condensateH(ground.SkinK, ground.Kind == "ice")
		physical -= sign * r.PhysicalWaterKG * specific
		storage, err := roundedWide(sign * float64(r.WaterKG) * specific)
		if err == nil {
			exact, err = whole.SubtractWideJ(exact, storage)
		}
		if err != nil {
			w.err = err
			return
		}
	}
	skin := w.ground()
	if ground.Kind == "ice" {
		skin++
	}
	w.post("pinned-skin-external-heat", w.ext(), skin, 0, physical, false, false, &exact)
	w.out.SurfaceFlux.PinnedHeatJ = physical
}
