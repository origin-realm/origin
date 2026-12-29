package profile

import "math"

// Forcing is stratosphere-adjusted, global-mean net radiative forcing in W/m²,
// positive downward. It is an anomaly, not absolute surface downwelling LW,
// a spectral radiation solver, a cloud adjustment, or a climate feedback.
type Forcing struct {
	CO2WPerM2 float64 `json:"co2_w_m2"`
	CH4WPerM2 float64 `json:"ch4_w_m2"`
	N2OWPerM2 float64 `json:"n2o_w_m2"`
}

func (f Forcing) TotalWPerM2() float64 {
	return f.CO2WPerM2 + f.CH4WPerM2 + f.N2OWPerM2
}

// ForcingRelativeTo implements Etminan et al. (2016), Table 1. Mean initial and
// final concentrations in the overlap terms make the result antisymmetric.
// No forcing rescaling or calibration to tas, a year-end state, or CO2 doubling.
func ForcingRelativeTo(current, baseline Gases) (Forcing, error) {
	if err := current.Validate(); err != nil {
		return Forcing{}, err
	}
	if err := baseline.Validate(); err != nil {
		return Forcing{}, err
	}
	c, m, n := float64(current.CO2MilliPPM)/1000, float64(current.CH4MilliPPB)/1000, float64(current.N2OMilliPPB)/1000
	c0, m0, n0 := float64(baseline.CO2MilliPPM)/1000, float64(baseline.CH4MilliPPB)/1000, float64(baseline.N2OMilliPPB)/1000
	cMean, mMean, nMean := (c+c0)/2, (m+m0)/2, (n+n0)/2
	dc := c - c0
	return Forcing{
		CO2WPerM2: (-2.4e-7*dc*dc + 7.2e-4*math.Abs(dc) - 2.1e-4*nMean + 5.36) * math.Log(c/c0),
		CH4WPerM2: (-1.3e-6*mMean - 8.2e-6*nMean + 0.043) * (math.Sqrt(m) - math.Sqrt(m0)),
		N2OWPerM2: (-8.0e-6*cMean + 4.2e-6*nMean - 4.9e-6*mMean + 0.117) * (math.Sqrt(n) - math.Sqrt(n0)),
	}, nil
}
