package entry

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const (
	residentForkVersion = "resident-rule/v1"
	taskForkChangeLimit = 64 << 10
	residentForkLimit   = taskForkChangeLimit + 1024
)

// RecordedResidentFork is a declaration sealed inside one native change.
// Checking its encoding is not independent verification of the work volume.
type RecordedResidentFork struct {
	Version string `json:"version"`
	ResidentForkReference
}

type recordedResidentFork struct {
	Source RecordedResidentFork `json:"residentRule"`
	Change json.RawMessage      `json:"change"`
}

func encodeRecordedResidentFork(change []byte, source ResidentForkReference) ([]byte, error) {
	if err := source.Validate(); err != nil {
		return nil, err
	}
	if _, err := residentTaskForkLaw(change); err != nil {
		return nil, err
	}
	var wire bytes.Buffer
	encoder := json.NewEncoder(&wire)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(recordedResidentFork{RecordedResidentFork{residentForkVersion, source}, change}); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(wire.Bytes(), []byte{'\n'}), nil
}

// residentTaskForkLaw validates just the ordinary task-v1 change shape for
// the provenance-bearing path. Only the task adapter can select and run it.
func residentTaskForkLaw(change []byte) (string, error) {
	var law string
	if len(change) > taskForkChangeLimit || !utf8.Valid(change) {
		return "", bad("resident rule change must be a bounded UTF-8 object")
	}
	fields := residenceObject(change)
	if json.Unmarshal(fields["law"], &law) != nil || !valid(law) ||
		(len(fields) != 1 && (len(fields) != 2 || fields["data"] == nil)) {
		return "", bad("resident rule change must name the explicitly selected law and optional task data")
	}
	if raw := fields["data"]; raw != nil {
		var text string
		if json.Unmarshal(raw, &text) != nil || !resident.JSONObject([]byte(text)) {
			return "", bad("resident rule task data must encode a JSON object")
		}
	}
	return law, nil
}

func isRecordedResidentFork(raw []byte) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && fields["residentRule"] != nil
}

// DecodeRecordedTaskFork unwraps a native task-v1 fork change only. Never
// use it to admit a public change; those must not supply this envelope.
func DecodeRecordedTaskFork(raw []byte) ([]byte, *RecordedResidentFork, error) {
	if !isRecordedResidentFork(raw) {
		return raw, nil, nil
	}
	var envelope recordedResidentFork
	if len(raw) > residentForkLimit || json.Unmarshal(raw, &envelope) != nil || envelope.Source.Version != residentForkVersion {
		return nil, nil, bad("invalid or unsupported resident-rule envelope")
	}
	canonical, err := encodeRecordedResidentFork(envelope.Change, envelope.Source.ResidentForkReference)
	if err != nil {
		return nil, nil, err
	}
	if !bytes.Equal(canonical, raw) {
		return nil, nil, bad("invalid or noncanonical resident-rule envelope")
	}
	return envelope.Change, &envelope.Source, nil
}
