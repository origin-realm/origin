// Package sensory puts one authored cell habitat on the shared timeline.
package sensory

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/perspective"
	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/sample"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/pack"
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

//go:embed world.json
var declaration []byte

type state struct {
	Policy  rules.Policy   `json:"policy"`
	Step    int            `json:"step"`
	Body    rules.State    `json:"body"`
	Receipt *rules.Receipt `json:"receipt,omitempty"`
	// Native replies are replay inputs, never inferred from the resulting choice.
	ResidentAnswers []rules.ResidentAnswer `json:"resident_answers,omitempty"`
}

func New() pack.World {
	w, law := WriterProgram()
	w.Advance = law.Ordinary()
	return w
}

func writerWorld() pack.World {
	return sample.Declare(declaration, pack.World{
		ID: "sensory", Initial: initial, Change: change, View: view,
		EventFields:         []string{"choice", "outcome", "reason", "signal", "vigor", "uptake"},
		LocalChoice:         localChoice,
		PortableLocalAnswer: portableLocalAnswer,
		StepAmounts: []pack.StepAmount{
			{Metric: pack.Metric{Key: "uptake", Name: "Nutrient uptake this step", Unit: "unit"}, Read: stepUptake},
		},
	})
}

func initial() ([]byte, error) { return at(rules.PolicyAdaptive, 0) }

func executionFor(policy rules.Policy) (rules.Execution, error) {
	if policy != rules.PolicyAdaptive && policy != rules.PolicyBaseline {
		return rules.Execution{}, fmt.Errorf("sensory: unknown comparison policy %q", policy)
	}
	config, err := rules.NewConfig(rules.ScenarioShifting, policy, rules.SensorIntact, true, true, rules.DefaultEntropySeed)
	if err != nil {
		return rules.Execution{}, err
	}
	return rules.PlanFor(config)
}

func at(policy rules.Policy, step int) ([]byte, error) {
	execution, err := executionFor(policy)
	if err != nil {
		return nil, err
	}
	trial, err := rules.SimulatePrefix(context.Background(), execution, step)
	if err != nil {
		return nil, err
	}
	s := state{Policy: policy, Step: step, Body: trial.State}
	if step > 0 {
		s.Receipt = &trial.Receipts[step-1]
	}
	return json.Marshal(s)
}

func advance(writer *writerRun, step int, previous, input []byte) ([]byte, error) {
	prior, err := stepState(step, previous)
	if err != nil {
		return nil, err
	}
	answer, err := readResidentAnswer(input)
	if err != nil {
		return nil, err
	}
	if writer != nil {
		return writer.advance(step, previous, prior, answer)
	}
	if len(prior.ResidentAnswers) == 0 && answer == nil {
		return at(prior.Policy, step)
	}
	run, err := restoreTrial(prior)
	if err != nil {
		return nil, err
	}
	return advanceTrial(run, step, prior, answer)
}

func stepState(step int, previous []byte) (state, error) {
	var prior state
	if err := json.Unmarshal(previous, &prior); err != nil {
		return state{}, err
	}
	if step < 1 || step > rules.MomentBudget || step != prior.Step+1 {
		return state{}, fmt.Errorf("sensory: step %d does not follow %d within the moment budget", step, prior.Step)
	}
	return prior, nil
}

func change(step int, previous, raw []byte) ([]byte, error) {
	policy, err := sample.Choice(raw, "policy")
	if err != nil {
		return nil, err
	}
	if policy == "" {
		return previous, nil
	}
	if step != 0 {
		return nil, fmt.Errorf("sensory: comparison policy can only change at step 0")
	}
	return at(rules.Policy(policy), 0)
}

func view(raw []byte) (map[string]any, error) {
	var s state
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	var moment spec.WorldMoment
	if s.Receipt != nil {
		moment = s.Receipt.Moment
	}
	alpha, beta := rules.EffectiveAmplitudes(moment, s.Body.Switch, s.Body.AlphaLigand, s.Body.BetaLigand)
	values := map[string]any{
		"policy": s.Policy, "site": s.Body.Site, "energy": s.Body.Energy, "drawn": s.Body.Drawn,
		"alpha_ligand": alpha, "beta_ligand": beta, "receipt": s.Receipt, "uptake": int64(0),
		"signal": int64(0), "vigor": int64(0), // nothing sensed before the first action
	}
	if s.Receipt != nil {
		values["choice"], values["outcome"], values["reason"] = s.Receipt.Choice, s.Receipt.Outcome, s.Receipt.Reason
		values["signal"], values["vigor"], values["uptake"] = s.Receipt.Sensed.Signal, s.Receipt.Sensed.Vigor, s.Receipt.Uptake
		if n := len(s.ResidentAnswers); n != 0 && s.ResidentAnswers[n-1].Step == s.Step {
			values["resident_answer"] = s.ResidentAnswers[n-1]
		}
		if s.Step > 0 && s.Receipt.Moment == spec.WorldMoment(s.Step-1) && s.Receipt.Choice != "" {
			values["perspective"] = perspective.Frame{At: s.Step, Actors: []perspective.Actor{{
				ID: "self.sensory.cell", Label: "cell", Scope: perspective.Sensed, Active: true,
				Seen: []perspective.Observation{
					{Label: "Signal", Value: s.Receipt.Sensed.Signal, Unit: "level"},
					{Label: "Vigor", Value: s.Receipt.Sensed.Vigor, Unit: "level"},
				},
				Action: &perspective.Action{Label: s.Receipt.Choice, Result: s.Receipt.Outcome, At: s.Step},
			}}}
		}
	}
	return values, nil
}

func stepUptake(step int, view map[string]any) (int64, bool) {
	receipt, _ := view["receipt"].(*rules.Receipt)
	if step < 1 || receipt == nil || receipt.Moment != spec.WorldMoment(step-1) {
		return 0, false
	}
	return receipt.Uptake, true
}
