package entry

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

const residentActionVersion = "resident-action/v1"
const residentDataActionVersion = "resident-action/v2"

// RecordedResidentSource is a declaration sealed with one native task action.
// Checking its encoding is not independent verification of the work volume.
type RecordedResidentSource struct {
	Version string `json:"version"`
	ResidentSuggestionReference
}

type recordedResidentAction struct {
	Source      RecordedResidentSource `json:"residentSource"`
	Input       json.RawMessage        `json:"input"`
	WithoutData bool                   `json:"withoutData,omitempty"`

	// Derived from Input; not serialized.
	action string
}

func canonicalRecordedResidentAction(input []byte, source RecordedResidentSource) (recordedResidentAction, error) {
	if err := source.Validate(); err != nil {
		return recordedResidentAction{}, err
	}
	action, withoutData, err := recordedTaskActionShape(input, source.Version)
	if err != nil {
		return recordedResidentAction{}, err
	}
	return recordedResidentAction{Source: source, Input: input, WithoutData: withoutData, action: action}, nil
}

func (recorded recordedResidentAction) encode() ([]byte, error) {
	wire, err := json.Marshal(recorded)
	if len(wire) > localQuestionLimit {
		return nil, bad("resident-action envelope exceeds the native admission limit")
	}
	return wire, err
}

// Derive the marker from the version and exact input, never from a claim in
// the envelope. A v2 action without data still needs its reviewed v2 offer.
func recordedTaskActionShape(raw []byte, version string) (action string, withoutData bool, err error) {
	if version == residentDataActionVersion {
		var step residentTaskDataStep
		if len(raw) <= LocalReplyLimit && strict(raw, &step) == nil {
			canonical, err := residentTaskDataInput(step.Action, []byte(step.Data))
			if err == nil && bytes.Equal(canonical, raw) {
				return step.Action, false, nil
			}
		}
	}
	var plain taskAction
	if (version == residentActionVersion || version == residentDataActionVersion) &&
		len(raw) <= LocalReplyLimit && json.Unmarshal(raw, &plain) == nil && plain.Action != "" {
		canonical, err := json.Marshal(plain)
		if err == nil && bytes.Equal(canonical, raw) {
			return plain.Action, version == residentDataActionVersion, nil
		}
	}
	if version == residentDataActionVersion {
		return "", false, bad("invalid recorded resident action and data")
	}
	return "", false, bad("recorded task input must be exactly one action")
}

type residentTaskDataStep struct {
	Action string `json:"action"`
	Data   string `json:"data"`
}

// Keep the original JSON object bytes inside the existing native string
// control. In particular neither the ledger nor an inspection rounds numbers
// or rewrites object contents before comparing the admitted input.
func residentTaskDataInput(action string, data []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if action == "" || len(action) > LocalReplyLimit || len(data) > LocalReplyLimit ||
		!utf8.Valid(data) || bytes.ContainsAny(data, "\r\n") {
		return nil, bad("resident data must be a single nonempty JSON object without repeated fields")
	}
	if open, err := dec.Token(); err != nil || open != json.Delim('{') || !dec.More() || !uniqueResidentJSON(dec, '{') {
		return nil, bad("resident data must be a single nonempty JSON object without repeated fields")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, bad("resident data must be a single nonempty JSON object without repeated fields")
	}
	wire, err := json.Marshal(residentTaskDataStep{action, string(data)})
	if len(wire) > LocalReplyLimit {
		return nil, bad("resident task input exceeds the native adoption limit")
	}
	return wire, err
}

// The opening delimiter was consumed by the caller. Use the decoder only to
// reject ambiguous structures, never to construct the data passed to the law.
func uniqueResidentJSON(dec *json.Decoder, open json.Delim) bool {
	var keys map[string]bool
	close := json.Delim(']')
	if open == '{' {
		keys = make(map[string]bool)
		close = '}'
	}
	for dec.More() {
		if keys != nil {
			token, err := dec.Token()
			key, ok := token.(string)
			if err != nil || !ok || keys[key] {
				return false
			}
			keys[key] = true
		}
		value, err := dec.Token()
		if err != nil {
			return false
		}
		if nested, ok := value.(json.Delim); ok && (nested != '{' && nested != '[' || !uniqueResidentJSON(dec, nested)) {
			return false
		}
	}
	token, err := dec.Token()
	return err == nil && token == close
}

// DecodeRecordedTaskInput separates a native host declaration from the raw
// action. Call only for a trusted task-v1 native step, never on nested data
// or on an input about to be admitted from a public caller.
func DecodeRecordedTaskInput(raw []byte) ([]byte, *RecordedResidentSource, error) {
	recorded, err := decodeRecordedResidentAction(raw)
	if err != nil {
		return nil, nil, err
	}
	if recorded == nil {
		return raw, nil, nil
	}
	return recorded.Input, &recorded.Source, nil
}

// Return the derived action only after the complete envelope is canonical.
// A nil result without error means the step had no resident declaration.
func decodeRecordedResidentAction(raw []byte) (*recordedResidentAction, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, nil
	}
	if fields["residentSource"] == nil {
		if fields["withoutData"] != nil {
			return nil, bad("withoutData requires a resident-action envelope")
		}
		return nil, nil
	}
	var envelope recordedResidentAction
	if len(raw) > localQuestionLimit || json.Unmarshal(raw, &envelope) != nil {
		return nil, bad("invalid or unsupported resident-action envelope")
	}
	recorded, err := canonicalRecordedResidentAction(envelope.Input, envelope.Source)
	if err != nil {
		return nil, err
	}
	canonical, err := recorded.encode()
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(canonical, raw) {
		return nil, bad("invalid or noncanonical resident-action envelope")
	}
	return &recorded, nil
}
