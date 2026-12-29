// Package orbit exposes the existing backwards ten-body orbital experiment.
package orbit

import (
	"bytes"
	"encoding/json"
	"fmt"

	solar "github.com/origin-realm/origin/world/solar"
	model "github.com/origin-realm/origin/world/solar/orbit"
	"github.com/origin-realm/origin/worldpack/pack"
)

func New() pack.World {
	return pack.World{
		Legacy: map[string]pack.Legacy{"orbit": {Rule: solar.OrbitV1()}},
		ID:     "orbit", Name: "Ten-Body Glacial Orbit", StepUnit: "100 Julian years backward", Steps: model.Steps,
		Controls: []pack.Control{},
		Metrics: []pack.Metric{
			{Key: "eccentricity", Name: "Earth's orbital eccentricity", Unit: "1"},
			{Key: "obliquity_deg", Name: "Obliquity", Unit: "deg"},
			{Key: "perihelion_deg", Name: "Perihelion angle from the vernal equinox", Unit: "deg"},
		},
		Initial: Initial, Advance: Advance, Change: Change, View: View,
	}
}

func Initial() ([]byte, error) { return json.Marshal(model.Initial()) }

func Advance(step int, previous, input []byte) ([]byte, error) {
	if err := emptyObject(input); err != nil {
		return nil, err
	}
	var s model.State
	if err := json.Unmarshal(previous, &s); err != nil {
		return nil, err
	}
	if s.Step != step-1 {
		return nil, fmt.Errorf("orbit: step %d does not follow %d", step, s.Step)
	}
	n, err := model.Advance(s)
	if err != nil {
		return nil, err
	}
	return json.Marshal(n)
}

func Change(at int, previous, change []byte) ([]byte, error) {
	if err := emptyObject(change); err != nil {
		return nil, err
	}
	var s model.State
	if err := json.Unmarshal(previous, &s); err != nil {
		return nil, err
	}
	if s.Step != at {
		return nil, fmt.Errorf("orbit: change at %d does not match state step %d", at, s.Step)
	}
	return bytes.Clone(previous), nil
}

func View(state []byte) (map[string]any, error) {
	var s model.State
	if err := json.Unmarshal(state, &s); err != nil {
		return nil, err
	}
	r := model.Elements(s)
	return map[string]any{
		"step": s.Step, "eccentricity": r.Eccentricity, "obliquity_deg": r.ObliquityDeg,
		"perihelion_deg": r.PerihelionDeg, "semi_major_axis_au": r.SemiMajorAxisAU,
		"years_before_start": r.YearsBeforeStart,
	}, nil
}

func emptyObject(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return fmt.Errorf("orbit: expected an empty object: %w", err)
	}
	if v == nil || len(v) != 0 {
		return fmt.Errorf("orbit: this frozen experiment has no adjustable controls; use {}")
	}
	return nil
}
