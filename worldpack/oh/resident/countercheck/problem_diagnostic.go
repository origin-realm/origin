package countercheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"unicode/utf8"
)

// problemCheckError keeps the lab sentinel reachable without printing the
// wrapped error, which might contain evidence or other submitted text.
type problemCheckError struct {
	message string
	cause   error
}

func (err problemCheckError) Error() string { return err.message }
func (err problemCheckError) Unwrap() error { return err.cause }

func verifyProblemDecision(name string, result []byte, runErr error) ([]byte, error) {
	if runErr != nil {
		return nil, problemCheckError{message: name + ": " + problemFailureMessage(result), cause: runErr}
	}
	accepted, err := verifyDecision(name, result, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: the checker did not return a verifiable verdict", name)
	}
	return accepted, nil
}

func problemFailureMessage(result []byte) string {
	const unknown = "The checker could not establish this proof"
	fields := decisionFields(result, "accepted", "code", "limit", "at", "step", "witness")
	if !bytes.Equal(fields["accepted"], []byte("false")) {
		return unknown
	}
	var code string
	if json.Unmarshal(fields["code"], &code) != nil {
		return unknown
	}
	switch code {
	case "resident_limit":
		var limit string
		if fields["step"] != nil || fields["witness"] != nil || json.Unmarshal(fields["limit"], &limit) != nil {
			return unknown
		}
		switch limit {
		case "problem_bytes", "input_bytes", "json_depth", "machine_size", "families", "definitions", "arity",
			"proof_nodes", "proof_actions", "split_width", "coefficients", "witness_work", "witness_bits":
			return "Verification did not finish (code=resident_limit, limit=" + limit + ")"
		}
	case "format", "machine", "problem_contract", "problem_machine", "problem_expected_rule", "problem_expected_terminal",
		"location", "register", "coverage", "instruction", "dependency", "progress", "branch", "level",
		"relay_machine", "relay_inline", "relay_missing_slot", "relay_same_rule", "relay_unused", "relay_expected_rule",
		"relay_slot", "relay_family", "relay_unwitnessed":
		if fields["limit"] != nil {
			return unknown
		}
		if rawStep := fields["step"]; rawStep != nil {
			// A resident leaf has at most 64 actions, followed by one target check.
			step, err := strconv.ParseUint(string(rawStep), 10, 8)
			if err != nil || step < 1 || step > 65 {
				return unknown
			}
			return fmt.Sprintf("The proof did not pass (code=%s, step=%d)", code, step)
		}
		return "The proof did not pass (code=" + code + ")"
	}
	return unknown
}

// decisionFields reads exactly one bounded object with approved, unique keys.
func decisionFields(result []byte, allowed ...string) map[string]json.RawMessage {
	if len(result) > maxDecisionBytes || !utf8.Valid(result) {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(result))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, len(allowed))
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || !slices.Contains(allowed, key) || fields[key] != nil {
			return nil
		}
		var raw json.RawMessage
		if decoder.Decode(&raw) != nil {
			return nil
		}
		fields[key] = raw
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil
	}
	return fields
}
