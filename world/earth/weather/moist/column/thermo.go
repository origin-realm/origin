package column

import (
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
)

const (
	T0       = 273.15 // liquid enthalpy zero; use absolute K for vapor pressure
	Gravity  = 9.80665
	Rd       = 8.31446261815324 / 0.02896546
	CPDry    = 3.5 * Rd
	Rv       = 461.5
	CPVapor  = 1850.0
	CPLiquid = 4186.0
	CPIce    = 2100.0
	Lv       = 2501000.0
	Lf       = 333550.0
)

func vaporH(t float64) float64 {
	return Lv + float64(CPVapor*(t-T0))
}

func condensateH(t float64, ice bool) float64 {
	if ice {
		return float64(CPIce*(t-T0)) - Lf
	}
	return CPLiquid * (t - T0)
}

func airCapacity(dry, vapor float64) float64 {
	return float64(CPDry*dry) + float64(CPVapor*vapor)
}

func airEnthalpy(dry, vapor, t float64) float64 {
	return float64(airCapacity(dry, vapor)*(t-T0)) + float64(Lv*vapor)
}

func airTemperature(dry, vapor, h float64) float64 {
	return T0 + (h-float64(Lv*vapor))/airCapacity(dry, vapor)
}

// SaturationPressurePa evaluates Murphy–Koop (2005) Eq. 7 (ice) or Eq. 10
// (liquid). Its caller selects the phase. No fixed or nominal layer pressure is
// involved. The liquid formula is used only within the package's T range.
func SaturationPressurePa(t float64, ice bool) float64 {
	if !supportedT(t) {
		return math.NaN()
	}
	logT := nearest.Log(t)
	if ice {
		return nearest.Exp(9.550426 - 5723.265/t + float64(3.53068*logT) - float64(0.00728332*t))
	}
	z := float64(0.0415 * (t - 218.8))
	var tanh float64
	if z >= 0 {
		exp := nearest.Exp(-2 * z)
		tanh = (1 - exp) / (1 + exp)
	} else {
		exp := nearest.Exp(2 * z)
		tanh = (exp - 1) / (1 + exp)
	}
	b := 53.878 - 1331.22/t - float64(9.44523*logT) + float64(0.014025*t)
	return nearest.Exp(54.842763 - 6763.22/t - float64(4.210*logT) + float64(0.000367*t) + float64(tanh*b))
}

// saturationRatio is kg vapor/kg dry air (not vapor/total mass). A vapor
// pressure at or above the total pressure cannot be reached by a finite ratio.
func saturationRatio(t, p float64, ice bool) float64 {
	e := SaturationPressurePa(t, ice)
	if e >= p {
		return math.Inf(1)
	}
	return (Rd / Rv) * e / (p - e)
}

func vaporSpecific(r float64) float64 {
	if math.IsInf(r, 1) {
		return 1
	}
	return r / (1 + r)
}

func virtualT(t, r float64) float64 {
	return t * (1 + float64((Rv/Rd)*r)) / (1 + r)
}

// condensation selects the adiabat intersection at fixed pressure using the
// initial enthalpy. At melting, a two-phase solution fills the enthalpy jump.
func condensation(dry, vapor, h, p float64) (temperature, liquid, ice float64) {
	t := airTemperature(dry, vapor, h)
	if !supportedT(t) || vapor <= dry*saturationRatio(t, p, t < T0) {
		return t, 0, 0
	}
	at := func(t float64, solid bool) (float64, float64) {
		v := math.Min(vapor, dry*saturationRatio(t, p, solid))
		c := vapor - v
		return airEnthalpy(dry, v, t) + float64(c*condensateH(t, solid)), c
	}
	lo, hi := t, math.Nextafter(332, t)
	solid := t < T0
	if solid {
		hIce, frozen := at(T0, true)
		if h <= hIce {
			hi = T0
		} else {
			hLiquid, melted := at(T0, false)
			if hLiquid > hIce && h <= hLiquid {
				portion := (h - hIce) / (hLiquid - hIce)
				return T0, portion * melted, (1 - portion) * frozen
			}
			lo, solid = T0, false
		}
	}
	for i := 0; i < 48; i++ {
		m := lo + (hi-lo)*0.5
		value, _ := at(m, solid)
		if value < h {
			lo = m
		} else {
			hi = m
		}
	}
	temperature = lo + (hi-lo)*0.5
	_, c := at(temperature, solid)
	if solid {
		return temperature, 0, c
	}
	return temperature, c, 0
}

// evaporation works in mass space so the depletion limit includes both cooling
// and the actual amount of liquid/ice available in the local precipitation pool.
func evaporation(dry, vapor, h, p, incoming, specificH float64, ice bool) float64 {
	if incoming <= 0 {
		return 0
	}
	unsaturated := func(m float64) bool {
		temp := airTemperature(dry, vapor+m, h+float64(m*specificH))
		return supportedT(temp) && vapor+m <= dry*saturationRatio(temp, p, ice)
	}
	if !unsaturated(0) {
		return 0
	}
	if unsaturated(incoming) {
		return incoming
	}
	lo, hi := 0.0, incoming
	for i := 0; i < 48; i++ {
		m := lo + (hi-lo)*0.5
		if unsaturated(m) {
			lo = m
		} else {
			hi = m
		}
	}
	return lo
}
