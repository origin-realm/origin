// Package catchment puts the remembered water-taking experiment on the shared timeline.
package catchment

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/perspective"
	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/sample"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/catchment"
	"github.com/origin-realm/origin/worldpack/pack"
)

//go:embed world.json
var declaration []byte

type state struct {
	Profile      string                     `json:"profile"`
	Policy       rules.ExperimentPolicy     `json:"policy"`
	Step         int                        `json:"step"`
	World        rules.State                `json:"world"`
	Receipt      *rules.Receipt             `json:"receipt,omitempty"`
	Grants       int                        `json:"collect_grants"`
	Denials      int                        `json:"collect_denials"`
	Intervention *rules.InterventionWitness `json:"intervention,omitempty"`
	// Only native seat steps add entries. Ordinary replay needs the answers
	// as inputs, not an inference from the actions the keeper took.
	ResidentAnswers []rules.ResidentAnswer  `json:"resident_answers,omitempty"`
	Lesson          *rules.ExperimentConfig `json:"lesson_config,omitempty"`
}

func configuredState(config rules.ExperimentConfig) state {
	s := state{Profile: config.Profile, Policy: config.Policy}
	if config.Lesson != nil {
		s.Lesson = &config
	}
	return s
}

func (s state) experimentConfig() (rules.ExperimentConfig, error) {
	if s.Lesson == nil {
		return rules.NewExperimentConfig(s.Profile, s.Policy)
	}
	if s.Lesson.Lesson == nil || s.Lesson.Profile != s.Profile || s.Lesson.Policy != s.Policy {
		return rules.ExperimentConfig{}, fmt.Errorf("catchment: carried lesson does not match the world configuration")
	}
	return *s.Lesson, rules.ValidateExperimentConfig(*s.Lesson)
}

func New() pack.World {
	w, law := WriterProgram()
	w.Advance = law.Ordinary()
	return w
}

func writerWorld() pack.World {
	return sample.Declare(declaration, pack.World{
		ID: "catchment", Initial: initial, Change: change, View: view,
		PrivateForkKey:      lessonForkKey,
		EventFields:         []string{"choice", "outcome", "reason", "rain"},
		StepIntent:          stepIntent,
		ReplacementOptions:  replacementOptions,
		ReadResearchStep:    readResearchStep,
		LocalChoice:         localChoice,
		PortableLocalAnswer: portableLocalAnswer,
		HistoryForkControls: []pack.Control{
			{Key: omitCollectKey, Name: "Omit one water-collection experience", Unit: "history step number", Type: "integer", Min: 1, Max: rules.MomentBudget, AtStart: true},
		},
		StepAmounts: []pack.StepAmount{
			{Metric: pack.Metric{Key: "driver_consumption", Name: "Water consumed this step", Unit: "unit"}, Read: stepConsumption},
			{Metric: pack.Metric{Key: "rain", Name: "Rainfall this step", Unit: "unit"}, Read: stepRain},
		},
	})
}

func initial() ([]byte, error) { return at("current", rules.PolicyAdaptive, 0) }

func at(profile string, policy rules.ExperimentPolicy, step int) ([]byte, error) {
	config, err := rules.NewExperimentConfig(profile, policy)
	if err != nil {
		return nil, err
	}
	return atConfig(config, step)
}

func atConfig(config rules.ExperimentConfig, step int) ([]byte, error) {
	writer, err := (stepPlan{config: config}).replay(step)
	if err != nil {
		return nil, err
	}
	return json.Marshal(writer.projected)
}

func (s *state) countCollect(choice, outcome string) {
	if choice != "collect" {
		return
	}
	if outcome == "granted" {
		s.Grants++
	} else {
		s.Denials++
	}
}

func advance(writer *writerRun, step int, previous, raw []byte) ([]byte, error) {
	plan, err := prepareStep(step, previous, raw)
	if err != nil {
		return nil, err
	}
	if writer == nil {
		writer, err = plan.replay(step - 1)
		if err != nil {
			return nil, err
		}
	} else if err := writer.bind(step, previous, plan.config); err != nil {
		return nil, err
	}
	if err := writer.apply(step, plan); err != nil {
		return nil, err
	}
	rawState, err := json.Marshal(writer.projected)
	if err == nil {
		writer.last = string(rawState)
	}
	return rawState, err
}

func change(step int, previous, raw []byte) ([]byte, error) {
	if sample.NoInput(raw) == nil {
		return previous, nil
	}
	if step != 0 {
		return nil, fmt.Errorf("catchment: rain and policy can only change at step 0")
	}
	var s state
	if err := json.Unmarshal(previous, &s); err != nil {
		return nil, err
	}
	omitted, err := parseOmitCollect(raw)
	if err != nil {
		return nil, err
	}
	if omitted != 0 {
		config, err := s.experimentConfig()
		if err != nil {
			return nil, err
		}
		config, err = config.WithoutCollect(omitted)
		if err != nil {
			return nil, err
		}
		return atConfig(config, 0)
	}
	if s.Lesson != nil {
		return nil, fmt.Errorf("catchment: a seeded history cannot take another lesson or change its starting controls")
	}
	source, err := decodeLessonChange(raw)
	if err != nil {
		return nil, err
	}
	if source != nil {
		if s.Policy != rules.PolicyAdaptive {
			return nil, fmt.Errorf("catchment: a collect lesson requires the adaptive policy")
		}
		config, err := s.experimentConfig()
		if err != nil {
			return nil, err
		}
		config, err = source.derive(config)
		if err != nil {
			return nil, err
		}
		return atConfig(config, 0)
	}
	if profile, err := sample.Choice(raw, "profile"); err == nil {
		return at(profile, s.Policy, 0)
	}
	policy, err := sample.Choice(raw, "policy")
	if err != nil {
		return nil, fmt.Errorf("catchment: change either profile or policy")
	}
	return at(s.Profile, rules.ExperimentPolicy(policy), 0)
}

func view(raw []byte) (map[string]any, error) {
	var s state
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	values := map[string]any{
		"profile": s.Profile, "policy": s.Policy, "reserve": s.World.Reserve, "effort": s.World.Effort,
		"store": s.World.Store, "obstruction": s.World.Obstruction, "collect_grants": s.Grants,
		"collect_denials": s.Denials, "receipt": s.Receipt, "rain": int64(0),
	}
	if s.Lesson != nil {
		values["lesson_collects"] = s.Lesson.LessonCollects()
	}
	if s.Receipt != nil {
		values["choice"], values["outcome"], values["reason"] = s.Receipt.Proposed, s.Receipt.Outcome, s.Receipt.Reason
		values["rain"] = s.Receipt.RainInput
		if attempt := keeperAttempt(s.Receipt); attempt != nil && attempt.HandoffChanged {
			values["handoff_changed_choice"] = true
		}
	}
	if s.Intervention != nil && s.Intervention.Step == s.Step {
		values["intervention"] = s.Intervention
	}
	if answers := s.ResidentAnswers; len(answers) != 0 && answers[len(answers)-1].Step == s.Step {
		values["resident_answer"] = answers[len(answers)-1]
	}
	if frame := keeperPerspective(s); frame != nil {
		values["perspective"] = frame
	}
	return values, nil
}

func stepReceipt(step int, view map[string]any) *rules.Receipt {
	receipt, _ := view["receipt"].(*rules.Receipt)
	if step < 1 || receipt == nil || receipt.Moment != spec.WorldMoment(step-1) {
		return nil
	}
	return receipt
}

func stepConsumption(step int, view map[string]any) (int64, bool) {
	if receipt := stepReceipt(step, view); receipt != nil {
		return receipt.DriverConsumption, true
	}
	return 0, false
}

func stepRain(step int, view map[string]any) (int64, bool) {
	if receipt := stepReceipt(step, view); receipt != nil {
		return receipt.RainInput, true
	}
	return 0, false
}

func readResearchStep(step int, view map[string]any) (pack.ResearchStep, bool) {
	if _, answered := view["resident_answer"]; answered {
		return pack.ResearchStep{}, false
	}
	receipt := stepReceipt(step, view)
	frame, _ := view["perspective"].(*perspective.Frame)
	if receipt == nil || frame == nil || frame.At != step || len(frame.Actors) != 1 ||
		!publicResearchChoice(receipt.Proposed) || (receipt.Outcome != "granted" && receipt.Outcome != "denied") ||
		view["choice"] != receipt.Proposed || view["outcome"] != receipt.Outcome {
		return pack.ResearchStep{}, false
	}
	keeper := frame.Actors[0]
	if keeper.ID != string(rules.KeeperSelf) || keeper.Scope != perspective.Sensed || !keeper.Active {
		return pack.ResearchStep{}, false
	}
	attempt := keeperAttempt(receipt)
	if attempt == nil {
		return pack.ResearchStep{}, false
	}
	result := pack.ResearchStep{Resident: keeper.ID, Choice: receipt.Proposed, Outcome: receipt.Outcome}
	if raw, present := view["intervention"]; present {
		witness, ok := raw.(*rules.InterventionWitness)
		if !ok || witness == nil || keeper.Action != nil || witness.Source != rules.ResearchInputSource ||
			witness.Step != step || witness.Moment != receipt.Moment || witness.Resident != rules.KeeperSelf ||
			witness.Choice != receipt.Proposed || witness.Outcome != receipt.Outcome || witness.Reason != receipt.Reason ||
			witness.DeliveryEvent != attempt.Percept.DeliveryEventID || witness.ObservationHash != attempt.Percept.ObservationHash ||
			!publicResearchChoice(witness.OriginalChoice) || witness.OriginalChoice == witness.Choice {
			return pack.ResearchStep{}, false
		}
		result.Original = witness.OriginalChoice
	} else if action := keeper.Action; action == nil || action.At != step ||
		action.Label != receipt.Proposed || action.Result != receipt.Outcome {
		return pack.ResearchStep{}, false
	}
	return result, true
}

func publicResearchChoice(choice string) bool {
	switch choice {
	case "collect", "rest", "inspect", "clear":
		return true
	}
	return false
}

func keeperPerspective(s state) *perspective.Frame {
	receipt := s.Receipt
	if s.Step <= 0 || receipt == nil || receipt.Moment != spec.WorldMoment(s.Step-1) || receipt.Proposed == "" {
		return nil
	}
	keeper := perspective.Actor{
		ID: string(rules.KeeperSelf), Label: "Water-collecting resident", Scope: perspective.Sensed,
		Active: true, Seen: keeperObservation(receipt),
	}
	if s.Intervention == nil || s.Intervention.Step != s.Step {
		keeper.Action = &perspective.Action{Label: receipt.Proposed, Result: receipt.Outcome, At: s.Step}
	}
	return &perspective.Frame{At: s.Step, Actors: []perspective.Actor{keeper}}
}

func keeperAttempt(receipt *rules.Receipt) *rules.ActionMemory {
	// Public and World are both after the action. Only the matching attempt
	// in the receipt preserves the authorized observation used to decide it.
	memory := receipt.Memory.Experiment
	if memory == nil || len(memory.Actions) == 0 {
		return nil
	}
	last := &memory.Actions[len(memory.Actions)-1]
	if last.Moment != receipt.Moment || last.Choice != receipt.Proposed || last.Outcome != receipt.Outcome ||
		last.Percept == nil || last.Percept.SelfID != rules.KeeperSelf || last.Percept.Sanctify() != nil {
		return nil
	}
	return last
}

func keeperObservation(receipt *rules.Receipt) []perspective.Observation {
	seen := []perspective.Observation{}
	last := keeperAttempt(receipt)
	if last == nil {
		return seen
	}
	visible, err := rules.PublicFromPercept(*last.Percept)
	if err != nil {
		return seen
	}
	seen = append(seen,
		perspective.Observation{Label: "Remaining water", Value: visible.Reserve, Unit: "unit"},
		perspective.Observation{Label: "Remaining effort", Value: visible.Effort, Unit: "point"},
	)
	if visible.Reading == rules.NoReading {
		return append(seen, perspective.Observation{Label: "Inspection reading", Value: "No reading"})
	}
	return append(seen, perspective.Observation{Label: "Inspection reading", Value: visible.Reading, Unit: "site"})
}
