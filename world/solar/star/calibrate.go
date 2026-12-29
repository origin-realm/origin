package star

import (
	"fmt"
	"math"
)

const (
	NominalRadiusM     = 6.957e8
	NominalLuminosityW = 3.828e26
	PhotosphericZX     = .0187
)

type Trial struct {
	Config
	RelativeL, RelativeR, RelativeZX float64 // signed errors, not ratios
}

// Compute an entire trajectory for every trial, not an adjustment of
// today's endpoint. Nothing here sees seismic or neutrino measurements.
func trial(c Config, current bool) (Trial, error) {
	s, e := initial(c, current)
	if e != nil {
		return Trial{}, e
	}
	for range Steps {
		if e = s.advance(EndMyr/Steps, true); e != nil {
			return Trial{}, e
		}
	}
	v := s.Grid[cells-1]
	return Trial{c, math.Exp(v.F[1])/1e7/NominalLuminosityW - 1, math.Exp(v.F[0])/100/NominalRadiusM - 1, v.Z/v.X/PhotosphericZX - 1}, nil
}

// Calibrate fits only the three standard boundary constraints. The small
// scatter from the discrete envelope boundary limits meaningful precision.
func Calibrate() ([]Trial, error)    { return calibrate(false) }
func CalibrateSF3() ([]Trial, error) { return calibrate(true) }
func calibrate(current bool) ([]Trial, error) {
	c := Config{.27, .015, 1.8}
	var log []Trial
	best := math.Inf(1)
	var optimum Trial
	for range 9 {
		v, e := trial(c, current)
		if e != nil {
			return log, e
		}
		log = append(log, v)
		err := max(math.Abs(v.RelativeL), math.Abs(v.RelativeR), math.Abs(v.RelativeZX))
		if err < best {
			best = err
			optimum = v
		}
		if best < 1e-5 {
			return log, nil
		}
		var a block
		for j, h := range []float64{.0005, .00008, .01} {
			u := c
			switch j {
			case 0:
				u.Y += h
			case 1:
				u.Z += h
			case 2:
				u.Alpha += h
			}
			t, e := trial(u, current)
			if e != nil {
				return log, e
			}
			a[0][j] = (t.RelativeL - v.RelativeL) / h
			a[1][j] = (t.RelativeR - v.RelativeR) / h
			a[2][j] = (t.RelativeZX - v.RelativeZX) / h
		}
		a[0][4], a[1][4], a[2][4] = -v.RelativeL, -v.RelativeR, -v.RelativeZX
		if !a.solve(3) {
			return log, fmt.Errorf("singular L/R/Z:X response near %+v; inspect the last trial", c)
		}
		c.Y += a[0][4]
		c.Z += a[1][4]
		c.Alpha += a[2][4]
	}
	if best > 1e-3 {
		return log, fmt.Errorf("calibration stalled at %.3g; inspect the last trial", best)
	}
	return append(log, optimum), nil
}

// Calibrated is the frozen v1 input, the final iterate of Calibrate.
// Do not fit the same targets again for counterfactual histories.
func Calibrated() Config {
	return Config{Y: .2634122219126332, Z: .01588915938109038, Alpha: 1.9418593823106785}
}

// CalibratedSF3 freezes the independent v2 fit, not a change to v1.
func CalibratedSF3() Config {
	return Config{Y: 0.2642647264696348, Z: 0.01583916838508457, Alpha: 1.9529703320566998}
}
