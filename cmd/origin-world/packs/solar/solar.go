// Package solar exposes the existing SF3 stellar calculation as a world pack.
package solar

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"

	model "github.com/origin-realm/origin/world/solar"
	"github.com/origin-realm/origin/world/solar/orbit"
	"github.com/origin-realm/origin/world/solar/star"
	"github.com/origin-realm/origin/worldpack/pack"
)

// State keeps the control separate from the physical structure. Turning CNO
// off at a boundary must not skip the original solver's initial relaxation.
type State struct {
	Model               star.State `json:"model"`
	CNO                 bool       `json:"cno"`
	PreviousLuminosityW float64    `json:"previous_luminosity_W"`
}

// FrozenLGM is the original 210-step, one-day-resolution orbital experiment.
// Source: cheng-taiyang's measured SF3 run with CNO disabled, solar-irradiance JSON, orbital field; the same
// result is used for both branches. This pack evolves the Sun, not the orbit.
var frozenLGM = orbit.Result{
	Eccentricity:     .01880552563487235,
	ObliquityDeg:     22.964846195374722,
	PerihelionDeg:    115.53379231618949,
	SemiMajorAxisAU:  1.000001054385727,
	YearsBeforeStart: 21000,
	JulianDateTDB:    -5208853.5,
}

func New() pack.World {
	return pack.World{
		Legacy: map[string]pack.Legacy{
			"solar":     {Rule: model.SolarV1(), Project: projectOld},
			"solar-sf3": {Rule: model.SolarV2(), Project: projectOld},
		},
		ID: "solar", Name: "Sun SF3", StepUnit: "45.7 Myr", Steps: star.Steps,
		Controls: []pack.Control{
			{Key: "cno", Name: "CNO nuclear reactions", Type: "boolean", Choices: []string{"false"}, Unit: "1", Note: "Can be turned off; once off, it cannot be turned back on. The balance begins changing from the next physical step; the physical structure at the switch point is not recomputed."},
			{Key: "alpha", Name: "Convective mixing length alpha", Type: "number", Unit: "1", Min: 1.01, Max: 2.99, Note: "Parameter for the mixing length / pressure scale height in the original SF3 model; can be set from 1.01 to 2.99, and applies on subsequent steps"},
		},
		Metrics: []pack.Metric{
			{Key: "luminosity_W", Name: "Luminosity", Unit: "W"},
			{Key: "radius_m", Name: "Radius", Unit: "m"},
			{Key: "alpha", Name: "Convective mixing length alpha", Unit: "1"},
			{Key: "daily_mean_TOA_W_m2", Name: "Daily mean top-of-atmosphere insolation at 65°N on June 21 under the fixed glacial orbit", Unit: "W/m²"},
		},
		Initial: Initial, Advance: Advance, Change: Change, View: View,
	}
}

func projectOld(previous, raw []byte, switched bool) ([]byte, error) {
	var a, b star.State
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	a = b
	if len(previous) > 0 {
		if err := json.Unmarshal(previous, &a); err != nil {
			return nil, err
		}
	}
	return json.Marshal(State{Model: b, CNO: b.CNO && !switched, PreviousLuminosityW: a.Snapshot().Luminosity})
}

func Initial() ([]byte, error) {
	s, err := star.InitialSF3(star.CalibratedSF3())
	if err != nil {
		return nil, err
	}
	return json.Marshal(State{Model: s, CNO: true, PreviousLuminosityW: s.Snapshot().Luminosity})
}

func Advance(step int, previous, input []byte) ([]byte, error) {
	if err := emptyObject(input); err != nil {
		return nil, err
	}
	s, err := decode(previous)
	if err != nil {
		return nil, err
	}
	s.PreviousLuminosityW = s.Model.Snapshot().Luminosity
	if err = s.Model.Advance(step, s.CNO); err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

func Change(at int, previous, change []byte) ([]byte, error) {
	s, err := decode(previous)
	if err != nil {
		return nil, err
	}
	if at < 0 || at > star.Steps || math.Abs(s.Model.AgeMyr-float64(at)*star.EndMyr/star.Steps) > 1e-6 {
		return nil, fmt.Errorf("solar: change at step %d does not match model age %.8g Myr", at, s.Model.AgeMyr)
	}
	var c struct {
		CNO   *bool    `json:"cno"`
		Alpha *float64 `json:"alpha"`
	}
	if err = strictObject(change, &c); err != nil {
		return nil, err
	}
	if c.CNO != nil {
		if *c.CNO && !s.CNO {
			return nil, fmt.Errorf("solar: this SF3 law cannot turn CNO back on; fork before it was disabled")
		}
		s.CNO = *c.CNO
	}
	if c.Alpha != nil {
		if !(*c.Alpha > 1 && *c.Alpha < 3) {
			return nil, fmt.Errorf("solar: alpha must be strictly between 1 and 3")
		}
		s.Model.Alpha = *c.Alpha
	}
	return json.Marshal(s)
}

func View(state []byte) (map[string]any, error) {
	var s State
	if err := json.Unmarshal(state, &s); err != nil {
		return nil, err
	}
	v := s.Model.Snapshot()
	l := v.Luminosity
	if v.Age > 0 {
		l += (s.PreviousLuminosityW - l) * frozenLGM.YearsBeforeStart / (1e6 * (star.EndMyr / star.Steps))
	}
	return map[string]any{
		"age_Myr": v.Age, "luminosity_W": v.Luminosity, "radius_m": v.Radius,
		"alpha": s.Model.Alpha, "cno": s.CNO,
		"daily_mean_TOA_W_m2":     orbit.Daily(frozenLGM, l, 65, 171.5),
		"insolation_orbit":        "fixed original orbit-v1, step 210 (21,000 Julian years before 2026-12-22 TDB)",
		"insolation_latitude_deg": 65, "insolation_day_0_based": 171.5,
	}, nil
}

func decode(raw []byte) (State, error) {
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	if !s.Model.SF3 || s.Model.AgeMyr < 0 || s.Model.AgeMyr > star.EndMyr || !(s.Model.Alpha > 1 && s.Model.Alpha < 3) {
		return s, fmt.Errorf("solar: incompatible SF3 state")
	}
	return s, nil
}

func emptyObject(raw []byte) error { var c struct{}; return strictObject(raw, &c) }

func strictObject(raw []byte, target any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	if bytes.TrimSpace(raw)[0] != '{' {
		return fmt.Errorf("solar: expected a JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("solar: invalid controls: %w", err)
	}
	for key, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("solar: %s needs a value, not null", key)
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return fmt.Errorf("solar: invalid controls: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("solar: trailing JSON data")
	}
	return nil
}
