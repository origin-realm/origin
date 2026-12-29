package countercheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	// PackedVersion identifies the protected standalone certificate transport.
	PackedVersion = "counter-packed/v1"
	// PackedHalts accepts only a complete independent proof of halting.
	PackedHalts = PackedVersion + "/halts"
)

var (
	ErrPackedUnfinished = errors.New("The packed counting certificate exceeds a limit; verification did not finish")
	ErrPackedRejected   = errors.New("The packed counting certificate or its original has an invalid format")
)

func packedMaterialCheck(machine func([]byte) (string, error), unpack func([]byte) ([]byte, error),
	check func(problem, original []byte) ([]byte, error)) oh.MaterialCheck {
	return oh.MaterialCheck{
		SeparateAnswer: true,
		Run: func(manifest oh.MaterialManifest, prior *oh.MaterialManifest) ([]byte, error) {
			if err := validateProblem(manifest.Original, machine); err != nil {
				return nil, fmt.Errorf("%s: %w", PackedHalts, err)
			}
			if prior != nil || len(manifest.Upstream) != 0 {
				return nil, fmt.Errorf("%s: unexpected upstream evidence", PackedHalts)
			}
			if err := validateProofBody(manifest); err != nil {
				return nil, fmt.Errorf("%s: %w", PackedHalts, err)
			}
			original, err := unpack(manifest.Body)
			if err != nil {
				message := "The package failed format or material checks"
				if errors.Is(err, ErrPackedUnfinished) {
					message = "The package exceeds the transfer budget; verification did not finish"
				}
				return nil, problemCheckError{message: PackedHalts + ": " + message, cause: err}
			}
			result, err := check(manifest.Original, original)
			if err != nil {
				return nil, problemCheckError{message: PackedHalts + ": " + packedFailureMessage(result), cause: err}
			}
			return verifyProblemDecision(PackedHalts, result, nil)
		},
	}
}

func packedFailureMessage(result []byte) string {
	const unknown = "The checker could not establish this proof"
	fields := decisionFields(result, "accepted", "code", "limit", "at", "step", "witness")
	var code string
	if !bytes.Equal(fields["accepted"], []byte("false")) || json.Unmarshal(fields["code"], &code) != nil {
		return unknown
	}
	switch code {
	case "resident_limit":
		var limit string
		if fields["step"] != nil || fields["witness"] != nil || json.Unmarshal(fields["limit"], &limit) != nil {
			return unknown
		}
		switch limit {
		case "problem_bytes", "machine_size", "input_bytes", "json_depth", "families", "definitions", "arity",
			"proof_nodes", "proof_actions", "split_width", "coefficients", "witness_bits",
			"budget_tokens", "budget_calls", "budget_work", "budget_refusal", "budget_value_bits":
			return "Verification did not finish (code=resident_limit, limit=" + limit + ")"
		}
	case "format", "machine", "problem_contract", "problem_machine", "problem_expected_halt",
		"location", "register", "coverage", "instruction", "dependency", "progress", "branch", "level":
		if fields["limit"] != nil {
			return unknown
		}
		if raw := fields["step"]; raw != nil {
			step, err := strconv.ParseUint(string(raw), 10, 16)
			if err != nil || step < 1 || step > 2049 {
				return unknown
			}
			return fmt.Sprintf("The proof did not pass (code=%s, step=%d)", code, step)
		}
		return "The proof did not pass (code=" + code + ")"
	}
	return unknown
}
