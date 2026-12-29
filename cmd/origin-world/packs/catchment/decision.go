package catchment

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/catchment"
	"github.com/origin-realm/origin/worldpack/pack"
)

func localChoice(step int, previous []byte) (pack.LocalChoice, error) {
	plan, err := prepareStep(step, previous, []byte("{}"))
	if err != nil {
		return pack.LocalChoice{}, err
	}
	offer := func() (rules.SeatView, spec.Hash, error) { return plan.seatOffer(step) }
	return pack.NativeSingleChoice(step, offer, seatChoiceIDs,
		errors.New(`Water-collection decisions accept exactly one action listed for this turn, e.g. {"choice":"inspect"}`))
}

func seatChoiceIDs(question rules.SeatView) []string {
	ids := make([]string, len(question.Choices))
	for i, choice := range question.Choices {
		ids[i] = choice.ID
	}
	return ids
}

func (plan stepPlan) seatOffer(step int) (rules.SeatView, spec.Hash, error) {
	writer, err := plan.replay(step - 1)
	if err != nil {
		return rules.SeatView{}, "", err
	}
	return writer.run.SeatOffer()
}

// Carry copies the native bytes, not a sanitized re-encoding. Accept only
// the exact envelope produced by this seat and reflected in the verified step.
func portableLocalAnswer(step int, completed, input []byte) bool {
	answer, err := readResidentAnswer(input)
	if err != nil || answer == nil || step < 1 || answer.Step != step {
		return false
	}
	canonical, err := pack.NativeChoiceAnswer(*answer).Encode()
	if err != nil || !bytes.Equal(input, canonical) {
		return false
	}
	var done state
	if json.Unmarshal(completed, &done) != nil || done.Step != step || len(done.ResidentAnswers) == 0 ||
		done.Intervention != nil && done.Intervention.Step == step {
		return false
	}
	receipt := done.Receipt
	return done.ResidentAnswers[len(done.ResidentAnswers)-1] == *answer &&
		receipt != nil && receipt.Moment == spec.WorldMoment(step-1) && receipt.Proposed == answer.Choice &&
		(receipt.Outcome == "granted" || receipt.Outcome == "denied")
}

func readResidentAnswer(raw []byte) (*rules.ResidentAnswer, error) {
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil || keys[pack.LocalAnswerKey] == nil {
		return nil, nil // The ordinary and research input decoder still checks this input.
	}
	var nested json.RawMessage
	if err := exactObject(raw, map[string]any{pack.LocalAnswerKey: &nested}); err != nil {
		return nil, fmt.Errorf("catchment: expected one resident answer object: %w", err)
	}
	var answer rules.ResidentAnswer
	if err := exactObject(nested, map[string]any{
		"step": &answer.Step, "choice": &answer.Choice,
		"input_hash": &answer.InputHash, "reply_digest": &answer.ReplyDigest,
	}); err != nil {
		return nil, fmt.Errorf("catchment: malformed resident answer: %w", err)
	}
	return &answer, nil
}
