// Package solar wires a Lagrangian stellar model and an independent
// backwards 10-body calculation to native ORIGIN law calls.
package solar

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/world/solar/orbit"
	"github.com/origin-realm/origin/world/solar/star"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// The state specification, initial composition, step sizes and numerical
// laws are frozen together at v1. Keep this entry point for v1 histories.
func SolarV1() timeline.Rule { return solarRule("solar", star.Initial, star.Calibrated()) }

// SolarV2 changes only the stellar law. The orbit and journal format are
// unchanged; the two solar realms have different genesis and rule IDs.
func SolarV2() timeline.Rule {
	return solarRule(timeline.SF3Kind, star.InitialSF3, star.CalibratedSF3())
}

func solarRule(kind string, initial func(star.Config) (star.State, error), configuration star.Config) timeline.Rule {
	return timeline.Rule{
		Kind: kind, Steps: star.Steps,
		Initial: func() ([]byte, error) {
			s, err := initial(configuration)
			if err != nil {
				return nil, err
			}
			return json.Marshal(&s)
		},
		Next: func(step int, prev []byte, cno bool) ([]byte, error) {
			var s star.State
			if err := json.Unmarshal(prev, &s); err != nil {
				return nil, err
			}
			if s.SF3 != (kind == timeline.SF3Kind) {
				return nil, fmt.Errorf("incompatible solar state for %s", kind)
			}
			if err := s.Advance(step, cno); err != nil {
				return nil, err
			}
			return json.Marshal(&s)
		},
	}
}

// OrbitV1 reopens the original backwards ten-body trajectory.
func OrbitV1() timeline.Rule {
	return timeline.Rule{
		Kind: "orbit", Steps: orbit.Steps,
		Initial: func() ([]byte, error) { return json.Marshal(orbit.Initial()) },
		Next: func(step int, prev []byte, _ bool) ([]byte, error) {
			var s orbit.State
			if err := json.Unmarshal(prev, &s); err != nil {
				return nil, err
			}
			if s.Step != step-1 {
				return nil, fmt.Errorf("orbit step %d does not follow %d", step, s.Step)
			}
			n, err := orbit.Advance(s)
			if err != nil {
				return nil, err
			}
			return json.Marshal(n)
		},
	}
}
