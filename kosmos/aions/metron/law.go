package metron

// This file owns the one deterministic world law and the two observation
// transforms. The law reads the hidden case only for the probe verb; no
// other verb, provider or gaze path receives it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/origin-realm/origin/genesis"
)

// WorldLaw is the single trusted callable for every METRON verb.
func WorldLaw(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	switch in.Prayer.VerbID {
	case PublishVerb:
		return publish(in)
	case ObserveVerb:
		return observe(in)
	case PrepareVerb:
		return prepare(in)
	case ProbeVerb:
		return probe(in)
	case WaitVerb:
		return genesis.LawImplementationResult{Values: map[string]any{}}, nil
	case ReportVerb:
		return report(in)
	default:
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "unknown metron verb")
	}
}

func contentOf(in genesis.LawInvocation) (string, error) {
	var payload struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(in.Prayer.Payload, &payload); err != nil {
		return "", genesis.Refuse(genesis.DenialInvariantViolation, "content payload")
	}
	return payload.Content, nil
}

func publish(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	if in.Subject.SelfID != Creator {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "creator authority")
	}
	content, err := contentOf(in)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if err := ExactContent(content, RequestMaxBytes); err != nil {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, err.Error())
	}
	return genesis.LawImplementationResult{Values: map[string]any{}}, nil
}

func observe(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	return genesis.LawImplementationResult{Values: map[string]any{}}, nil
}

func labOf(in genesis.LawInvocation) (Lab, error) {
	text, ok := in.Reads[LabPath].(string)
	if !ok {
		return Lab{}, genesis.Refuse(genesis.DenialInvariantViolation, "lab carrier")
	}
	lab, err := DecodeLab(text)
	if err != nil {
		return Lab{}, genesis.Refuse(genesis.DenialInvariantViolation, err.Error())
	}
	return lab, nil
}

func caseOf(in genesis.LawInvocation) (Case, error) {
	text, ok := in.Reads[SecretPath].(string)
	if !ok {
		return Case{}, genesis.Refuse(genesis.DenialInvariantViolation, "hidden case carrier")
	}
	c, err := ParseCase(text)
	if err != nil {
		return Case{}, genesis.Refuse(genesis.DenialInvariantViolation, err.Error())
	}
	return c, nil
}

func encodeLab(lab Lab) (genesis.LawImplementationResult, error) {
	text, err := EncodeLab(lab)
	if err != nil {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "lab encoding")
	}
	return genesis.LawImplementationResult{Values: map[string]any{LabPath: text}}, nil
}

func prepare(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	lab, err := labOf(in)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if lab.Ready {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "sample already prepared")
	}
	if lab.Cartridges < 1 {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "no unused cartridge")
	}
	lab.Cartridges--
	lab.SampleSerial++
	lab.ActiveSample = fmt.Sprintf("%s/sample-%d", in.Subject.SelfID, lab.SampleSerial)
	lab.Ready = true
	lab.U = 1
	return encodeLab(lab)
}

func probe(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	var payload struct {
		Variable string `json:"variable"`
		Value    int64  `json:"value"`
	}
	if err := json.Unmarshal(in.Prayer.Payload, &payload); err != nil {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "probe payload")
	}
	if !ProbeOffered(payload.Variable, payload.Value) {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "probe outside the finite menu")
	}
	lab, err := labOf(in)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if !lab.Ready {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "no prepared sample")
	}
	if lab.Credits < 1 {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "no assay credit")
	}
	c, err := caseOf(in)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	x, y, err := Measure(c, payload.Variable, payload.Value)
	if err != nil {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, err.Error())
	}
	lab.Measurements = append(lab.Measurements, Measurement{
		SampleID: lab.ActiveSample, Variable: payload.Variable, Value: payload.Value,
		X: x.String(), Y: y.String(), At: uint64(in.Moment),
	})
	lab.Credits--
	lab.Ready = false
	lab.ActiveSample = ""
	return encodeLab(lab)
}

func report(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	content, err := contentOf(in)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	lab, err := labOf(in)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if len(lab.Report) > 0 && string(lab.Report) != "null" {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "report is terminal for this resident")
	}
	parsed, err := ValidateReport(content)
	if err != nil {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, err.Error())
	}
	requestID, _ := in.Reads[RequestIDPath].(string)
	if requestID == "" || parsed.RequestID != requestID {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "report does not acknowledge the committed request")
	}
	lab.Report = json.RawMessage(content)
	lab.ReportRaw = content
	return encodeLab(lab)
}

// ProjectIdentity passes one identity field through unchanged.
func ProjectIdentity(in genesis.ObservationInvocation) (any, error) { return in.Value, nil }

// ProjectLab parses one lab carrier into the object a resident receives.
func ProjectLab(in genesis.ObservationInvocation) (any, error) {
	text, ok := in.Value.(string)
	if !ok {
		return nil, errors.New("metron: lab carrier is not text")
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("metron: lab carrier: %w", err)
	}
	return value, nil
}
