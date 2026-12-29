//origin:resident

package witness

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

func LocalDecisionProgram() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat) {
	return New(), timeline.ScopedLaw{}, pack.LocalDecisionSeat{
		Question:      witnessLocalQuestion,
		Prior:         witnessPriorDecision,
		ReplyEvidence: witnessReplyEvidence,
		Binding:       "witness/v1",
	}
}

// These types whitelist model-visible fields, rather than serializing the full
// witness view or filtering a raw observation by names to remove.
type localAdvice struct {
	Harmful  bool `json:"harmful"`
	Decisive bool `json:"decisive"`
}

type localExperience struct {
	Frames [][]bool `json:"frames"`
	Result string   `json:"result"`
}

type localCognition struct {
	Advice               *localAdvice      `json:"advice,omitempty"`
	Recent               []localExperience `json:"recent,omitempty"`
	Conflict             []localExperience `json:"conflict,omitempty"`
	OtherConflict        []localExperience `json:"other_conflict,omitempty"`
	WitnessConflict      []localExperience `json:"witness_conflict,omitempty"`
	WitnessOtherConflict []localExperience `json:"witness_other_conflict,omitempty"`
	WitnessHere          *localExperience  `json:"witness_here,omitempty"`
	WitnessContrast      *localExperience  `json:"witness_contrast,omitempty"`
	PriorEffect          *priorEffect      `json:"prior_effect,omitempty"`
}

type witnessDecisionInput struct {
	Op          string `json:"op"`
	At          int    `json:"at"`
	Observation int    `json:"observation"`
	Choice      string `json:"choice"`
	ReplyDigest string `json:"reply_digest"`
}

func witnessLocalQuestion(next int, previous []byte) (pack.LocalChoice, error) {
	var state struct {
		ReadingOffer *struct {
			ID               int      `json:"id"`
			Frames           [][]bool `json:"frames"`
			AllowPriorEffect bool     `json:"allow_prior_effect"`
		} `json:"reading_offer"`
		Observation *struct {
			ID      int      `json:"id"`
			Frames  [][]bool `json:"frames"`
			Reading string   `json:"reading"`
			Through int      `json:"through"`
		} `json:"observation"`
		Choice    json.RawMessage `json:"choice"`
		Cognition *localCognition `json:"cognition"`
	}
	if err := json.Unmarshal(previous, &state); err != nil {
		return pack.LocalChoice{}, err
	}
	if state.ReadingOffer != nil {
		offer := state.ReadingOffer
		return readingLocalQuestion(next, offer.ID, offer.Frames, offer.AllowPriorEffect), nil
	}
	if state.Observation == nil || len(state.Choice) != 0 {
		return pack.LocalChoice{}, pack.ErrNoLocalDecision
	}
	public := struct {
		Frames                    [][]bool        `json:"frames"`
		Cognition                 *localCognition `json:"cognition,omitempty"`
		EarlierExperiencesOmitted bool            `json:"earlier_experiences_omitted,omitempty"`
	}{
		Frames:    state.Observation.Frames,
		Cognition: state.Cognition,
		EarlierExperiencesOmitted: (state.Observation.Reading == "contrast" || state.Observation.Reading == priorEffectReading) &&
			state.Observation.Through > maxHistory,
	}
	return pack.LocalChoice{Question: public, Record: func(reply []byte) ([]byte, error) {
		var fields map[string]json.RawMessage
		var choice string
		if json.Unmarshal(reply, &fields) != nil || len(fields) != 1 ||
			json.Unmarshal(fields["choice"], &choice) != nil || choice != "act" && choice != "skip" {
			return nil, pack.InvalidLocalReply("Direct-experience decisions accept only {\"choice\":\"act\"} or {\"choice\":\"skip\"}")
		}
		operation, err := json.Marshal(witnessDecisionInput{
			Op: "choose", At: next - 1, Observation: state.Observation.ID,
			Choice: choice, ReplyDigest: fmt.Sprintf("%x", sha256.Sum256(reply)),
		})
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Event string `json:"event"`
		}{string(operation)})
	}}, nil
}

func readingLocalQuestion(next, offer int, frames [][]bool, allowPriorEffect bool) pack.LocalChoice {
	type option struct {
		ID          string `json:"id"`
		Description string `json:"description"`
	}
	public := struct {
		Frames   [][]bool `json:"frames"`
		Readings []option `json:"readings"`
		Reply    string   `json:"reply"`
	}{
		Frames: frames,
		Readings: []option{
			{ID: "recent", Description: "The two most recent observed outcomes, regardless of source."},
			{ID: "contrast", Description: "Look for external evidence in the same window; if only one outcome appears there, also look, if any, for external evidence in an adjacent window that differs at exactly one point and has only the opposite outcome."},
			{ID: "empty", Description: "Do not read past experience."},
		},
		Reply: `Before the question, choose only a reading, not an action. Reply with only a JSON object containing a reading field: {"reading":"recent"}, {"reading":"contrast"}, or {"reading":"empty"}.`,
	}
	if allowPriorEffect {
		public.Readings = append(public.Readings, option{ID: priorEffectReading, Description: "Compare advice with and without same-window history, and see which outcomes have occurred locally in the same window."})
		public.Reply = `Before the question, choose only a reading, not an action. Reply with only a JSON object containing a reading field: {"reading":"recent"}, {"reading":"contrast"}, {"reading":"empty"}, or {"reading":"prior-effect"}.`
	}
	return pack.LocalChoice{Question: public, Record: func(reply []byte) ([]byte, error) {
		var fields map[string]json.RawMessage
		var reading string
		if entryFields(json.NewDecoder(bytes.NewReader(reply))) != nil ||
			json.Unmarshal(reply, &fields) != nil || len(fields) != 1 ||
			json.Unmarshal(fields["reading"], &reading) != nil || !validOfferedReading(reading, allowPriorEffect) {
			return nil, pack.InvalidLocalReply(public.Reply)
		}
		event, err := json.Marshal(struct {
			Op      string `json:"op"`
			At      int    `json:"at"`
			Offer   int    `json:"offer"`
			Reading string `json:"reading"`
		}{"choose_reading", next - 1, offer, reading})
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Event string `json:"event"`
		}{string(event)})
	}}
}

func witnessPriorDecision(step int, input []byte) string {
	choice, ok := witnessPriorReply(step, input)
	if !ok {
		return ""
	}
	return fmt.Sprintf("Selected %s (observation %d, reply_digest=%s)", choice.Choice, choice.Observation, choice.ReplyDigest)
}

func witnessReplyEvidence(step int, input []byte) pack.LocalReplyEvidence {
	choice, ok := witnessPriorReply(step, input)
	if !ok {
		return pack.LocalReplyEvidence{}
	}
	return pack.LocalReplyEvidence{Action: choice.Choice, ReplyDigest: choice.ReplyDigest}
}

func witnessPriorReply(step int, input []byte) (operation, bool) {
	choice, err := decodeOperation(input)
	ok := err == nil && choice.Op == "choose" && choice.At != nil && *choice.At == step-1 &&
		choice.Observation > 0 && choice.Observation < step &&
		(choice.Choice == "act" || choice.Choice == "skip") && validDigest(choice.ReplyDigest)
	return choice, ok
}
