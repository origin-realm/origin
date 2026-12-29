package catchment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/sample"
	rules "github.com/origin-realm/origin/worldpack/catchment"
	"github.com/origin-realm/origin/worldpack/pack"
)

type stepPlan struct {
	config       rules.ExperimentConfig
	intervention *rules.Intervention
	priorAnswers []rules.ResidentAnswer
	answer       *rules.ResidentAnswer
}

func (plan stepPlan) researchAt(step int) *rules.Intervention {
	if plan.intervention != nil && plan.intervention.Step == step {
		return plan.intervention
	}
	return nil
}

// runStep shares only the law's input dispatch, not the resulting projection.
// An older research input is replayed at its own step, never submitted again.
func (plan stepPlan) runStep(run *rules.ExperimentRun, step int) (rules.Receipt, *rules.InterventionWitness, error) {
	if plan.answer != nil {
		receipt, err := run.AdvanceResident(context.Background(), *plan.answer)
		return receipt, nil, err
	}
	return run.Advance(context.Background(), step, plan.researchAt(step))
}

func prepareStep(step int, previous, raw []byte) (stepPlan, error) {
	var s state
	if err := json.Unmarshal(previous, &s); err != nil {
		return stepPlan{}, err
	}
	if step < 1 || step != s.Step+1 {
		return stepPlan{}, fmt.Errorf("catchment: step %d does not follow %d", step, s.Step)
	}
	config, err := s.experimentConfig()
	if err != nil {
		return stepPlan{}, err
	}
	plan := stepPlan{config: config, priorAnswers: s.ResidentAnswers}
	if s.Intervention != nil {
		if s.Intervention.Step < 1 || s.Intervention.Step > s.Step {
			return stepPlan{}, errors.New("catchment: carried research input is outside the prior history")
		}
		// Only the input is replayed. The old witness does not decide.
		plan.intervention = &s.Intervention.Intervention
	}
	last := 0
	for _, answer := range plan.priorAnswers {
		if answer.Step <= last || answer.Step > s.Step || plan.researchAt(answer.Step) != nil {
			return stepPlan{}, errors.New("catchment: carried resident answers do not match the prior history")
		}
		last = answer.Step
	}
	plan.answer, err = readResidentAnswer(raw)
	if err != nil {
		return stepPlan{}, err
	}
	if plan.answer != nil {
		if plan.answer.Step != step {
			return stepPlan{}, fmt.Errorf("catchment: resident answer names step %d, not absolute step %d", plan.answer.Step, step)
		}
		return plan, nil
	}
	input, err := readIntervention(raw)
	if err != nil {
		return stepPlan{}, err
	}
	if input != nil {
		if input.Step != step {
			return stepPlan{}, fmt.Errorf("catchment: intervention names step %d, not absolute step %d", input.Step, step)
		}
		if plan.intervention != nil {
			return stepPlan{}, errors.New("catchment: research input is single-use")
		}
		plan.intervention = input
	}
	return plan, nil
}

func stepIntent(step int, previous, raw []byte) (pack.StepIntent, error) {
	return resolveStepIntent(step, previous, raw, stepPlan.replay)
}

func resolveStepIntent(step int, previous, raw []byte, replay func(stepPlan, int) (*writerRun, error)) (pack.StepIntent, error) {
	plan, err := prepareStep(step, previous, raw)
	if err != nil {
		return pack.StepIntent{}, err
	}
	if plan.answer != nil {
		return pack.StepIntent{}, errors.New("catchment: a resident answer is not a research input")
	}
	writer, err := replay(plan, step-1)
	if err != nil {
		return pack.StepIntent{}, err
	}
	input := plan.researchAt(step)
	choice, err := writer.run.StepIntent(context.Background(), step, input)
	if err != nil {
		return pack.StepIntent{}, err
	}
	return pack.StepIntent{Identity: choice, Explicit: input != nil, SingleUse: input != nil}, nil
}

const interventionKey = "intervention"

func replacementOptions(step int, previous []byte) ([]pack.ReplacementOption, error) {
	plan, err := prepareStep(step, previous, []byte("{}"))
	if err != nil {
		return nil, err
	}
	if plan.intervention != nil {
		return nil, errors.New("catchment: research input is single-use")
	}
	question, _, err := plan.seatOffer(step)
	if err != nil {
		return nil, err
	}
	options := make([]pack.ReplacementOption, 0, len(question.Choices))
	for _, choice := range question.Choices {
		input := rules.Intervention{Step: step, Resident: rules.KeeperSelf, Choice: choice.ID}
		raw, err := json.Marshal(map[string]rules.Intervention{interventionKey: input})
		if err != nil {
			return nil, err
		}
		options = append(options, pack.ReplacementOption{ID: choice.ID, Description: choice.Description, Input: raw})
	}
	return options, nil
}

func readIntervention(raw []byte) (*rules.Intervention, error) {
	if sample.NoInput(raw) == nil {
		return nil, nil
	}
	var nested json.RawMessage
	if err := exactObject(raw, map[string]any{interventionKey: &nested}); err != nil {
		return nil, fmt.Errorf("catchment: expected one intervention object: %w", err)
	}
	var input rules.Intervention
	if err := exactObject(nested, map[string]any{"step": &input.Step, "resident": &input.Resident, "choice": &input.Choice}); err != nil {
		return nil, fmt.Errorf("catchment: intervention requires step, resident and choice: %w", err)
	}
	return &input, nil
}

// exactObject consumes each named field exactly once, with no extra values
// or case-insensitive aliases. json.Valid also rejects trailing data.
func exactObject(raw []byte, fields map[string]any) error {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return errors.New("invalid JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if open, err := decoder.Token(); err != nil || open != json.Delim('{') {
		return errors.New("expected an object")
	}
	seen := make(map[string]bool, len(fields))
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		name, _ := key.(string)
		value, known := fields[name]
		if !known || seen[name] {
			return fmt.Errorf("unknown or repeated field %q", name)
		}
		if err := decoder.Decode(value); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		seen[name] = true
	}
	if len(seen) != len(fields) {
		return errors.New("missing field")
	}
	return nil
}
