// Package cistern runs the deterministic six-action cistern on the shared timeline.
package cistern

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/sample"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/cistern"
	"github.com/origin-realm/origin/worldpack/pack"
)

//go:embed world.json
var declaration []byte

type state struct {
	rules.State
	Step    int    `json:"step"`
	Pending string `json:"pending,omitempty"`
	Choice  string `json:"choice"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

func New() pack.World {
	return sample.Declare(declaration, pack.World{
		ID: "cistern", Initial: initial, Advance: advance, Change: change, View: view,
		EventFields: []string{"choice", "outcome", "reason"},
	})
}

func initial() ([]byte, error) {
	return json.Marshal(state{State: rules.State{Level: rules.InitialLevel, Capacity: rules.Capacity, Target: rules.Target}})
}

func advance(step int, previous, raw []byte) ([]byte, error) {
	var s state
	if err := json.Unmarshal(previous, &s); err != nil {
		return nil, err
	}
	if step != s.Step+1 || step > rules.MomentBudget {
		return nil, fmt.Errorf("cistern: invalid step %d", step)
	}
	choice, err := sample.Choice(raw, "choice")
	if err != nil {
		return nil, err
	}
	if choice == "" {
		choice = s.Pending
	}
	if choice == "" {
		choice = rules.ChoiceOrder()[step-1]
	}
	prayer, err := rules.PrayerFor(spec.WorldMoment(step-1), choice)
	if err != nil {
		return nil, err
	}
	s.Step, s.Pending, s.Choice, s.Outcome, s.Reason = step, "", choice, "granted", ""
	if prayer.VerbID == rules.VerbWait {
		s.Waits++
		return json.Marshal(s)
	}
	result, err := rules.Adjust(genesis.LawInvocation{
		Prayer: prayer, Reads: map[string]any{rules.SubjectLevelPath: s.Level},
	})
	if err != nil {
		return nil, err
	}
	level, ok := result.Values[rules.SubjectLevelPath].(int64)
	if !ok {
		return nil, fmt.Errorf("cistern: the authored law returned no whole water level")
	}
	if level < 0 || level > s.Capacity {
		s.Outcome = "denied"
		s.Reason = string(genesis.DenialInvariantViolation)
		return json.Marshal(s)
	}
	s.Level = level
	if prayer.VerbID == rules.VerbDrain {
		s.Drains++
	} else {
		s.Fills++
	}
	return json.Marshal(s)
}

func change(at int, previous, raw []byte) ([]byte, error) {
	choice, err := sample.Choice(raw, "choice")
	if err != nil {
		return nil, err
	}
	if choice == "" {
		return previous, nil
	}
	if at >= rules.MomentBudget {
		return nil, fmt.Errorf("cistern: all %d actions were spent", rules.MomentBudget)
	}
	if _, err := rules.PrayerFor(spec.WorldMoment(at), choice); err != nil {
		return nil, err
	}
	var s state
	if err := json.Unmarshal(previous, &s); err != nil {
		return nil, err
	}
	s.Pending = choice
	return json.Marshal(s)
}

func view(raw []byte) (map[string]any, error) {
	var values map[string]any
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	delete(values, "pending")
	return values, nil
}
