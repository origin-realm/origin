//origin:resident

package sensory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/pack"
	rules "github.com/origin-realm/origin/worldpack/sensory"
	"github.com/origin-realm/origin/worldpack/timeline"
)

func LocalDecisionProgram() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat) {
	world, law := WriterProgram()
	seat := localDecisionSeatBase()
	seat.Question = localChoice
	return world, law, seat
}

func localDecisionSeatBase() pack.LocalDecisionSeat {
	return pack.LocalDecisionSeat{
		Prior:         priorLocalDecision,
		ReplyEvidence: priorReplyEvidence,
		Binding:       "sensory-cell/v1",
		NativeRecord:  true,
		Handoff: &pack.LocalDecisionHandoff{
			Kind: "sensory_handoff", Facts: handoffFacts, Permit: nativeHandoff, Record: recordHandoff,
		},
	}
}

func localChoice(step int, previous []byte) (pack.LocalChoice, error) {
	prior, err := stepState(step, previous)
	if err != nil {
		return pack.LocalChoice{}, err
	}
	run, err := restoreTrial(prior)
	if err != nil {
		return pack.LocalChoice{}, err
	}
	choice, err := nativeChoice(step, run.SeatOffer)
	if err != nil {
		return pack.LocalChoice{}, err
	}
	current, ok := choice.Question.(rules.SeatView)
	if !ok {
		return choice, nil
	}
	if step == rules.MomentBudget {
		// The original answer remains available, but there is no next seat view.
		choice.Trial = &pack.LocalChoiceTrial{}
		return choice, nil
	}
	choice.Trial = &pack.LocalChoiceTrial{
		ReplyGuide: pack.NativeSingleChoiceReplyGuide,
		Next: func(ctx context.Context, input []byte) (json.RawMessage, error) {
			answer, err := readResidentAnswer(input)
			if err != nil || answer == nil {
				return nil, errors.New("sensory: try requires a proposed resident action")
			}
			// This is the detached cell that produced this offer, not the
			// native writer. Do not return its full settlement or world state.
			if _, err := run.AdvanceResident(ctx, *answer); err != nil {
				return nil, err
			}
			next, _, err := run.SeatOffer()
			if err != nil {
				return nil, err
			}
			return json.Marshal(next)
		},
		Valid: func(action string, next json.RawMessage) bool {
			return validTrialSeatView(current, action, next)
		},
	}
	return choice, nil
}

func nativeChoice(step int, offer func() (rules.SeatView, spec.Hash, error)) (pack.LocalChoice, error) {
	return pack.NativeSingleChoice(step, offer, seatChoiceIDs,
		pack.InvalidLocalReply(`Cell decisions accept exactly one action listed for this turn, e.g. {"choice":"hold"}`))
}

func validTrialSeatView(current rules.SeatView, action string, raw json.RawMessage) bool {
	var next rules.SeatView
	if json.Unmarshal(raw, &next) != nil || next.Step != current.Step+1 ||
		!slices.Equal(next.Choices, current.Choices) {
		return false
	}
	last := next.PreviousAction
	if last == nil || last.Step != current.Step || last.Choice != action ||
		last.Sensed != current.Observation || (last.Outcome != "granted" && last.Outcome != "denied") {
		return false
	}
	if sensed := next.Observation; sensed.Signal < 0 || sensed.Signal > rules.BandCap ||
		sensed.Vigor < 0 || sensed.Vigor > rules.VigorBandCap {
		return false
	}
	// The original SeatView encoding—not a loosely typed JSON object. This
	// also rejects any unknown, missing or duplicate fields at any level.
	canonical, err := json.Marshal(next)
	return err == nil && bytes.Equal(raw, canonical)
}

func seatChoiceIDs(question rules.SeatView) []string {
	ids := make([]string, len(question.Choices))
	for i, choice := range question.Choices {
		ids[i] = choice.ID
	}
	return ids
}

func readResidentAnswer(raw []byte) (*rules.ResidentAnswer, error) {
	input, err := readResidentInput(raw)
	return input.Answer, err
}

func priorLocalDecision(step int, input []byte) string {
	proof := priorReplyEvidence(step, input)
	if proof.Action == "" {
		return ""
	}
	return fmt.Sprintf("Direct resident response: %s (reply_digest=%s)", proof.Action, proof.ReplyDigest)
}

func priorReplyEvidence(step int, input []byte) pack.LocalReplyEvidence {
	answer, err := readResidentAnswer(input)
	if err != nil || answer == nil || answer.Step != step || answer.Choice == "" || answer.ReplyDigest == "" {
		return pack.LocalReplyEvidence{}
	}
	return pack.LocalReplyEvidence{Action: answer.Choice, ReplyDigest: string(answer.ReplyDigest)}
}

// Carry takes only the exact answer already applied to this verified step.
func portableLocalAnswer(step int, completed, input []byte) bool {
	answer, err := readResidentAnswer(input)
	if err != nil || answer == nil || step != answer.Step {
		return false
	}
	var done state
	if json.Unmarshal(completed, &done) != nil || done.Step != step || len(done.ResidentAnswers) == 0 {
		return false
	}
	receipt := done.Receipt
	return done.ResidentAnswers[len(done.ResidentAnswers)-1] == *answer &&
		receipt != nil && receipt.Moment == spec.WorldMoment(step-1) && receipt.Choice == answer.Choice &&
		(receipt.Outcome == "granted" || receipt.Outcome == "denied")
}
