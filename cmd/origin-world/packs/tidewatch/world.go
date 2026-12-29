// Package tidewatch installs the Kelp Hollow tide law on the shared timeline.
package tidewatch

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/sample"
	"github.com/origin-realm/origin/worldpack/pack"
	rules "github.com/origin-realm/origin/worldpack/tidewatch"
)

//go:embed world.json
var declaration []byte

type state struct {
	Tide    int64  `json:"tide"`
	Stage   string `json:"stage"`
	Watches int    `json:"watches"`
}

func New() pack.World {
	return sample.Declare(declaration, pack.World{
		ID: "tidewatch", Initial: initial, Advance: advance, Change: sample.NoChanges,
		View: view,
	})
}

func initial() ([]byte, error) { return json.Marshal(state{Stage: "slack"}) }

func advance(step int, previous, input []byte) ([]byte, error) {
	if err := sample.NoInput(input); err != nil {
		return nil, err
	}
	var s state
	if err := json.Unmarshal(previous, &s); err != nil {
		return nil, err
	}
	if s.Watches != step-1 {
		return nil, fmt.Errorf("tidewatch: step %d does not follow watch %d", step, s.Watches)
	}
	next := rules.Tide(s.Tide)
	return json.Marshal(state{Tide: next, Stage: rules.Stage(s.Tide, next), Watches: step})
}

func view(raw []byte) (map[string]any, error) {
	var s state
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return map[string]any{"tide": s.Tide, "stage": s.Stage, "watches": s.Watches}, nil
}
