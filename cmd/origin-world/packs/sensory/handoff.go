package sensory

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/sample"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

// The optional permit is part of the native, committed choice. Its fields
// name parts of the predecessor's ordinary SeatView, not values supplied by
// the caller. A host seal binds the previous cut and the physical book.
type handoffPermission struct {
	Binding string   `json:"binding"`
	Fields  []string `json:"fields"`
}

type residentInput struct {
	Answer  *rules.ResidentAnswer `json:"residentAnswer"`
	Handoff *handoffPermission    `json:"sensoryHandoffV1,omitempty"`
}

// recordHandoff attaches a closed, explicit consent marker to a native
// choice already admitted by the ordinary seat. The digest still describes
// the actual reply bytes; it is never used to infer consent.
func recordHandoff(native, reply []byte, binding string, fields []string) ([]byte, error) {
	input, err := readResidentInput(native)
	if err != nil {
		return nil, err
	}
	permission := handoffPermission{Binding: binding, Fields: fields}
	if input.Answer == nil || input.Answer.Step < 2 || input.Handoff != nil || !permission.valid() {
		return nil, errors.New("sensory: invalid handoff permit")
	}
	input.Answer.ReplyDigest = spec.DigestOf(reply)
	input.Handoff = &permission
	return json.Marshal(input)
}

// nativeHandoff returns the permit in one exact, verified native action.
// A replayed old choice, even one with an identical action, has no permit.
func nativeHandoff(step int, native []byte) (binding string, fields []string) {
	input, err := readResidentInput(native)
	if err != nil || input.Answer == nil || input.Answer.Step != step || input.Handoff == nil {
		return "", nil
	}
	return input.Handoff.Binding, input.Handoff.Fields
}

// handoffFields allows either or both parts of PreviousAction, once each.
func handoffFields(fields []string) bool {
	return len(fields) > 0 && len(fields) <= 2 &&
		(len(fields) != 2 || fields[0] != fields[1]) &&
		!slices.ContainsFunc(fields, func(field string) bool { return field != "choice" && field != "outcome" })
}

func (permission handoffPermission) valid() bool {
	digest, ok := strings.CutPrefix(permission.Binding, "decision-bind/v1:")
	_, err := hex.DecodeString(digest)
	return ok && len(digest) == 64 && strings.ToLower(digest) == digest && err == nil && handoffFields(permission.Fields)
}

func readResidentInput(raw []byte) (residentInput, error) {
	if sample.NoInput(raw) == nil {
		return residentInput{}, nil
	}
	var input residentInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return residentInput{}, errors.New("sensory: expected a native resident answer or an empty input")
	}
	encoded, err := json.Marshal(input)
	if err != nil || input.Answer == nil || input.Answer.Step < 1 || !bytes.Equal(raw, encoded) ||
		input.Handoff != nil && (input.Answer.Step < 2 || !input.Handoff.valid()) {
		return residentInput{}, errors.New("sensory: malformed native resident answer")
	}
	return input, nil
}

// Project only the parts of the previous action that this seat allows the
// predecessor to share. No state, sensed values, or receipt are in the offer.
func handoffFacts(question any) (int, map[string]string) {
	view, ok := question.(rules.SeatView)
	if !ok || view.PreviousAction == nil || view.PreviousAction.Step != view.Step-1 {
		return 0, nil
	}
	last := view.PreviousAction
	return last.Step, map[string]string{"choice": last.Choice, "outcome": last.Outcome}
}
