package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const residentInputMatchFlag = "check-input"

var errResidentInputMatchScope = errors.New("--check-input is only for an external review without a pinned contract in a standalone ordinary materials volume. Do not combine it with --contract. Nothing was recorded")

const (
	inputReportMatches       = "matches"
	inputReportMismatch      = "mismatch"
	inputReportNotComparable = "not-comparable"
)

type residentInputMatch struct {
	SubmissionRef oh.Ref `json:"submissionRef"`
	Status        string `json:"status"`
	Meaning       string `json:"meaning"`
}

func (cmd command) residentCanMatchInputs(s oh.Snapshot, row oh.Row) bool {
	_, continued := s.Continuation()
	if !cmd.materialOnly || !cmd.explicitLedger || cmd.parentDir != "" || continued ||
		row.Question.Material == "" || row.Question.MaterialChecker != "" || !resident.OnlyMaterial(row.Question) {
		return false
	}
	contract, err := resident.QuestionContract(row.Question)
	return err == nil && contract == ""
}

var residentReportInputNames = [...]string{"taskId", "submissionRef", "originalSha256", "bodySha256"}

// Retain raw values for the recognized top-level fields only. A nil value
// marks ambiguity (duplicate or case alias); an absent key marks no claim.
func residentInputReportFields(stdout []byte) map[string]json.RawMessage {
	if !resident.JSONObject(stdout) {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(stdout))
	if _, err := decoder.Token(); err != nil {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	names := append(residentReportInputNames[:], "verifierSha256", "engineSha256", "ok", "checks")
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil
		}
		name, _ := key.(string)
		for _, canonical := range names {
			if !strings.EqualFold(canonical, name) {
				continue
			}
			if _, seen := fields[canonical]; seen || name != canonical {
				value = nil
			}
			fields[canonical] = value
			break
		}
	}
	return fields
}

func residentCompareReportInputs(fields map[string]json.RawMessage, d resident.Detail, ticket oh.Ref) string {
	if d.Submission == nil || !rules.ValidRef(ticket) {
		return inputReportNotComparable
	}
	for _, name := range residentReportInputNames {
		if _, present := fields[name]; !present {
			return inputReportNotComparable
		}
	}
	want := [...]string{d.Task.Task, string(ticket),
		string(oh.BytesDigest([]byte(d.Original))), string(oh.BytesDigest([]byte(d.Body)))}
	for i, name := range residentReportInputNames {
		var value string
		if json.Unmarshal(fields[name], &value) != nil || value != want[i] {
			return inputReportMismatch
		}
	}
	return inputReportMatches
}

func residentReportDigest(raw json.RawMessage) bool {
	var value oh.Ref
	return json.Unmarshal(raw, &value) == nil && rules.ValidRef(value)
}

func checkResidentInputReport(stdout []byte, d resident.Detail, ticket oh.Ref) error {
	fields := residentInputReportFields(stdout)
	if residentCompareReportInputs(fields, d, ticket) != inputReportMatches {
		return errors.New("--check-input: stdout must explicitly report the same task ID, the full submission ticket, and the SHA-256 digests of the actual original and body. Nothing was recorded")
	}
	if !residentReportDigest(fields["verifierSha256"]) {
		return errors.New("--check-input: stdout must contain exactly one well-formed verifierSha256. Nothing was recorded")
	}
	if engine, present := fields["engineSha256"]; present && !residentReportDigest(engine) {
		return errors.New("--check-input: if stdout reports engineSha256, it must be unique and well-formed. Nothing was recorded")
	}
	var checks []string
	if !bytes.Equal(fields["ok"], []byte("true")) || json.Unmarshal(fields["checks"], &checks) != nil || len(checks) == 0 {
		return errors.New("--check-input: stdout must explicitly report ok:true and a nonempty checks array of assertion names. Nothing was recorded")
	}
	for _, name := range checks {
		if strings.TrimSpace(name) == "" {
			return errors.New("--check-input: assertion names in checks must not be empty. Nothing was recorded")
		}
	}
	return nil
}

// Detail has already paired the receipt with the archived report and its
// exact filing. Do not borrow a prior report after a new submission.
func (cmd command) residentRecordedInputMatch(s oh.Snapshot, d resident.Detail) *residentInputMatch {
	if d.Receipt == nil || d.Receipt.Contract != "" || !cmd.residentCanMatchInputs(s, d.Task) {
		return nil
	}
	ticket := d.Receipt.Submission
	status := residentCompareReportInputs(residentInputReportFields([]byte(d.Stdout)), d, ticket)
	const boundary = "Only the four declarations in the original stdout are compared with the listed submission ticket. The handoff's inputMatch does not check ok, checks, or the exit code; a failed report can still show matches. The external verifier was not rerun. This cannot establish what the program actually read, the verifier's identity, whether the result was correct, or whether --check-input was used at the time. The original verdict is unchanged."
	var meaning string
	switch status {
	case inputReportMatches:
		meaning = "The reported task ID, submission ticket, original digest, and body digest match this ticket."
	case inputReportMismatch:
		meaning = "The four declarations do not match this ticket, or the fields are ambiguous."
	default:
		meaning = "The four input declarations are incomplete and cannot be compared."
	}
	return &residentInputMatch{SubmissionRef: ticket, Status: status, Meaning: meaning + boundary}
}
