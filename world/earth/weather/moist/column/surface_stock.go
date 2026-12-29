package column

import "fmt"

// SurfaceStock initializes stored liquid water or ice from whole kg and an
// absolute temperature in K. Temperature must be strictly between 123 K and
// 332 K; kg may be zero but not negative. The caller selects the phase; this
// function does not decide whether water freezes or melts.
//
// HeatJ is the signed enthalpy in whole joules, relative to liquid water at T0.
// It uses the phase's heat capacity and, for ice, includes the fusion offset.
// The calculation uses float64 before rounding; WaterKG retains kg exactly.
func SurfaceStock(kg int64, temperatureK float64, ice bool) (Stock, error) {
	if kg < 0 || !supportedT(temperatureK) {
		return Stock{}, fmt.Errorf("invalid surface initialization")
	}
	j, err := roundedWide(float64(kg) * condensateH(temperatureK, ice))
	return Stock{WaterKG: kg, HeatJ: j}, err
}
