// Package press adapts the existing 13-measure author starter to worldpack.
package press

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/pack"
)

const minInkPerSheet = 2

type state struct {
	Ink   int  `json:"ink"`
	Print int  `json:"printed"`
	Light bool `json:"light_plate"`
}

func New() pack.World {
	return pack.World{
		ID: "press", Name: "Print Shop", StepUnit: "shift", Steps: 12,
		Metrics: []pack.Metric{
			{Key: "ink", Name: "Remaining ink", Unit: "unit"},
			{Key: "printed", Name: "Printed sheets", Unit: "sheet"},
		},
		Controls: []pack.Control{
			{Key: "light_plate", Name: "Switch to the light plate", Type: "boolean"},
		},
		Initial: func() ([]byte, error) { return json.Marshal(state{Ink: 13}) },
		Advance: advance,
		Change:  change,
		Accepts: func(int, []byte, []byte) error {
			return errors.New("The print shop advances one shift without input; use fork to change it")
		},
		View: view,
	}
}

func advance(_ int, prev, _ []byte) ([]byte, error) {
	var s state
	if err := json.Unmarshal(prev, &s); err != nil {
		return nil, err
	}
	if s.Ink >= minInkPerSheet {
		use := minInkPerSheet
		if !s.Light && s.Ink >= 8 {
			use = 3
		}
		s.Ink -= use
		s.Print++
	}
	return json.Marshal(s)
}

func change(_ int, prev, edit []byte) ([]byte, error) {
	var s state
	if err := json.Unmarshal(prev, &s); err != nil {
		return nil, err
	}
	var control map[string]json.RawMessage
	if err := json.Unmarshal(edit, &control); err != nil {
		return nil, err
	}
	if len(control) > 0 {
		raw, ok := control["light_plate"]
		if !ok || len(control) != 1 || string(raw) != "true" && string(raw) != "false" {
			return nil, fmt.Errorf("Switch to the light plate must be set to true or false")
		}
		s.Light = string(raw) == "true"
	}
	return json.Marshal(s)
}

func view(raw []byte) (map[string]any, error) {
	var current map[string]any
	if err := json.Unmarshal(raw, &current); err != nil {
		return nil, err
	}

	ink, hasInk := current["ink"].(float64)
	printed, hasPrinted := current["printed"].(float64)
	light, hasPlate := current["light_plate"].(bool)
	if hasInk && hasPrinted && hasPlate {
		current["atlas_scene"] = scene(int(ink), int(printed), light)
	}
	return current, nil
}

func scene(ink, printed int, light bool) pack.PerspectiveScene {
	inkUnit, inkVerb := "units", "remain"
	if ink == 1 {
		inkUnit, inkVerb = "unit", "remains"
	}
	nextPlate := "standard plate"
	if light {
		nextPlate = "light plate"
	}

	var line string
	switch {
	case printed == 0:
		line = fmt.Sprintf("Ink: %d %s. Enough for six sheets? Try the %s for one shift.", ink, inkUnit, nextPlate)
	case printed == 6 && ink == 0:
		line = "The sixth sheet is on the press; the ink pot is exactly empty."
	case ink < minInkPerSheet:
		line = fmt.Sprintf("There are %d sheets on the press. The ink pot has %d %s of ink left, not enough for another sheet.", printed, ink, inkUnit)
	case printed == 1:
		line = fmt.Sprintf("First sheet printed. %d %s of ink %s. Next: %s. Enough for six sheets?", ink, inkUnit, inkVerb, nextPlate)
	default:
		line = fmt.Sprintf("There are %d sheets on the press, and %d %s of ink %s. Next shift uses the %s.", printed, ink, inkUnit, inkVerb, nextPlate)
	}

	result := pack.PerspectiveScene{Line: line}
	if !light && ink >= minInkPerSheet && (printed == 1 || printed == 2) {
		// Leave the second opportunity open: trying it lets the visitor
		// discover that switching plates one shift later saves no ink.
		result.Offers = []pack.PerspectiveOffer{{
			Label: "Use the light plate next shift", Control: "light_plate", Value: true,
		}}
	}
	return result
}
